// Adapted from ranxi2001/sub2api @ 9620d315, LGPL-3.0-or-later.
package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	MiniMaxH3EndpointCreate            GrokMediaEndpoint        = "minimax_h3_create"
	MiniMaxH3EndpointStatus            GrokMediaEndpoint        = "minimax_h3_status"
	MiniMaxH3EndpointContent           GrokMediaEndpoint        = "minimax_h3_content"
	OpenAIEndpointCapabilityMiniMaxH3  OpenAIEndpointCapability = "minimax_h3"
	MiniMaxH3PriceFamily                                        = "minimax-h3"
	MiniMaxH3PerSecond                                          = "per_second"
	MiniMaxH3PerRequest                                         = "per_request"
	miniMaxH3MaxMultipartFieldBytes                             = 64 << 10
	miniMaxH3MaxMultipartMetadataBytes                          = 4 << 20
)

func (e GrokMediaEndpoint) IsMiniMaxH3() bool {
	return e == MiniMaxH3EndpointCreate || e == MiniMaxH3EndpointStatus || e == MiniMaxH3EndpointContent
}

func MiniMaxH3TaskKey(id string) string { return "minimax-h3:" + strings.TrimSpace(id) }

func parseMiniMaxH3SecondsString(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	duration, err := strconv.Atoi(trimmed)
	if err != nil || duration < 1 || duration > MiniMaxH3VideoBillingMaxDurationSeconds || trimmed != strconv.Itoa(duration) {
		return 0, fmt.Errorf("seconds must be an integer from 1 to %d", MiniMaxH3VideoBillingMaxDurationSeconds)
	}
	return duration, nil
}

func isMiniMaxH3ResolutionKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case VideoBillingResolution480P, VideoBillingResolution768P, VideoBillingResolution1080P:
		return true
	default:
		return false
	}
}

func isValidMiniMaxH3TariffKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == MiniMaxH3PerSecond || k == MiniMaxH3PerRequest || isMiniMaxH3ResolutionKey(k) {
		return true
	}
	_, ok := miniMaxH3RequestSeconds(k)
	return ok
}

// MiniMaxH3HasResolutionPricing reports whether the group's minimax-h3 tariff
// configures at least one output resolution tier (480p / 768p / 1080p).
func MiniMaxH3HasResolutionPricing(prices map[string]map[string]float64) bool {
	tariff := miniMaxH3TariffFromPrices(prices)
	for key := range tariff {
		if isMiniMaxH3ResolutionKey(key) {
			return true
		}
	}
	return false
}

func miniMaxH3TariffFromPrices(prices map[string]map[string]float64) map[string]float64 {
	if len(prices) == 0 {
		return nil
	}
	if tariff, ok := prices[MiniMaxH3PriceFamily]; ok && len(tariff) > 0 {
		return tariff
	}
	matched := make([]string, 0, len(prices))
	for family, tariff := range prices {
		if strings.ToLower(strings.TrimSpace(family)) == MiniMaxH3PriceFamily && len(tariff) > 0 {
			matched = append(matched, family)
		}
	}
	if len(matched) == 0 {
		return nil
	}
	sort.Strings(matched)
	return prices[matched[0]]
}

// normalizeMiniMaxH3ResolutionField normalizes H3 resolution labels (480p/768p/1080p;
// 720p maps to 768p under H3). Intentionally isolated from LookupVideoBillingResolution
// so other video models keep their exact existing rules.
func normalizeMiniMaxH3ResolutionField(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VideoBillingResolution480P:
		return VideoBillingResolution480P, true
	case VideoBillingResolution720P, VideoBillingResolution768P:
		return VideoBillingResolution768P, true
	case VideoBillingResolution1080P:
		return VideoBillingResolution1080P, true
	default:
		return "", false
	}
}

// normalizeMiniMaxH3Size maps WxH size strings (by short side: <=480 -> 480p,
// <=768 -> 768p, <=1088 && long <=2560 -> 1080p) as well as resolution labels.
func normalizeMiniMaxH3Size(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", false
	}
	if parts := strings.Split(trimmed, "x"); len(parts) == 2 {
		wStr, hStr := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		w, errW := strconv.Atoi(wStr)
		h, errH := strconv.Atoi(hStr)
		if errW != nil || errH != nil || w <= 0 || h <= 0 || wStr != strconv.Itoa(w) || hStr != strconv.Itoa(h) {
			return "", false
		}
		shortSide, longSide := w, h
		if shortSide > longSide {
			shortSide, longSide = h, w
		}
		switch {
		case shortSide <= 480:
			return VideoBillingResolution480P, true
		case shortSide <= 768:
			return VideoBillingResolution768P, true
		case shortSide <= 1088 && longSide <= 2560:
			return VideoBillingResolution1080P, true
		default:
			return "", false
		}
	}
	return normalizeMiniMaxH3ResolutionField(trimmed)
}

// NormalizeMiniMaxH3ResolutionOrDefault normalizes an H3 resolution/size value
// onto 480p / 768p / 1080p, defaulting to 768p when empty or unrecognized.
func NormalizeMiniMaxH3ResolutionOrDefault(raw string) string {
	if tier, ok := normalizeMiniMaxH3Size(raw); ok {
		return tier
	}
	return VideoBillingResolution768P
}

type miniMaxH3ResolutionCandidate struct {
	source     string
	raw        string
	normalizer func(string) (string, bool)
}

func resolveMiniMaxH3ResolutionSources(candidates []miniMaxH3ResolutionCandidate, preErr error) (string, error) {
	resolved := ""
	resolvedSource := ""
	resErr := preErr
	for _, cand := range candidates {
		val := strings.TrimSpace(cand.raw)
		if val == "" {
			continue
		}
		tier, ok := cand.normalizer(val)
		if !ok {
			if resErr == nil {
				resErr = fmt.Errorf("unsupported MiniMax-H3 output resolution in %s: %q", cand.source, val)
			}
			continue
		}
		if resolved == "" {
			resolved = tier
			resolvedSource = cand.source
		} else if resolved != tier && resErr == nil {
			resErr = fmt.Errorf("conflicting MiniMax-H3 output resolutions: %s=%s conflicts with %s=%s", resolvedSource, resolved, cand.source, tier)
		}
	}
	if resolved == "" {
		resolved = VideoBillingResolution768P
	}
	return resolved, resErr
}

func parseMiniMaxH3OptionalStringField(val gjson.Result, fieldName string) (string, error) {
	if !val.Exists() || val.Type == gjson.Null {
		return "", nil
	}
	if val.Type != gjson.String {
		return "", fmt.Errorf("unsupported MiniMax-H3 output resolution in %s: must be a string", fieldName)
	}
	return val.String(), nil
}

const maxVideoJSONInspectDepth = 16

func inspectJSONVideoValue(val gjson.Result) (bool, error) {
	if !val.Exists() || val.Type == gjson.Null {
		return false, nil
	}
	if val.Type == gjson.String {
		return strings.TrimSpace(val.String()) != "", nil
	}
	if !val.IsArray() && !val.IsObject() {
		return false, nil
	}
	type frame struct {
		isObject   bool
		expectKey  bool
		currentKey string
		allowVideo bool
	}
	dec := json.NewDecoder(strings.NewReader(val.Raw))
	stack := make([]frame, 0, maxVideoJSONInspectDepth)
	found := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return false, fmt.Errorf("invalid media reference JSON")
		}
		if delim, ok := tok.(json.Delim); ok {
			switch delim {
			case '[', '{':
				if len(stack) >= maxVideoJSONInspectDepth {
					return false, fmt.Errorf("media reference nesting exceeds maximum depth of %d", maxVideoJSONInspectDepth)
				}
				parentAllows := true
				if len(stack) > 0 {
					parent := &stack[len(stack)-1]
					if parent.isObject {
						parentAllows = parent.allowVideo && parent.currentKey == "video_url"
						parent.expectKey = true
						parent.currentKey = ""
					} else {
						parentAllows = parent.allowVideo
					}
				}
				stack = append(stack, frame{
					isObject:   delim == '{',
					expectKey:  delim == '{',
					allowVideo: parentAllows,
				})
			case ']', '}':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
			continue
		}
		if len(stack) == 0 {
			continue
		}
		top := &stack[len(stack)-1]
		if top.isObject {
			if top.expectKey {
				if key, ok := tok.(string); ok {
					top.currentKey = key
				} else {
					top.currentKey = ""
				}
				top.expectKey = false
				continue
			}
			if top.allowVideo && (top.currentKey == "url" || top.currentKey == "video_url") {
				if s, ok := tok.(string); ok && strings.TrimSpace(s) != "" {
					found = true
				}
			}
			top.expectKey = true
			top.currentKey = ""
			continue
		}
		if top.allowVideo {
			if s, ok := tok.(string); ok && strings.TrimSpace(s) != "" {
				found = true
			}
		}
	}
}

func isMiniMaxH3VideoUploadField(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "video" || lower == "video_url" || lower == "reference_video" ||
		lower == "base_video" || lower == "input_video" || lower == "reference_videos" ||
		strings.HasPrefix(lower, "reference_videos[") || strings.HasPrefix(lower, "video[") {
		return true
	}
	return false
}

func isMiniMaxH3ImageUploadField(name string) bool {
	if isGrokMediaImageUploadField(name) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "first_frame_image", "last_frame_image", "image_url", "input_reference[]", "input_references":
		return true
	default:
		return strings.HasPrefix(lower, "input_references[") || strings.HasPrefix(lower, "input_reference[")
	}
}

func isVideoFileExtension(fileName string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(fileName))) {
	case ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v", ".mpeg", ".mpg":
		return true
	default:
		return false
	}
}

func isImageFileExtension(fileName string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(fileName))) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".avif", ".heic", ".heif":
		return true
	default:
		return false
	}
}

func collectMiniMaxH3MetadataContent(meta gjson.Result, info *GrokMediaRequestInfo) error {
	if info == nil || !meta.Exists() || !meta.IsObject() {
		return nil
	}
	for _, item := range meta.Get("content").Array() {
		itemType := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
		switch itemType {
		case "image_url":
			info.InputImageCount++
			if u := extractGrokMediaImageURL(item); u != "" {
				info.InputImageURLs = append(info.InputImageURLs, u)
			}
		case "video_url":
			info.HasInputVideo = true
		default:
			hasVid, err := inspectJSONVideoValue(item.Get("video_url"))
			if err != nil {
				return err
			}
			if hasVid {
				info.HasInputVideo = true
			}
		}
	}
	return nil
}

func collectMiniMaxH3TopLevelMedia(body []byte, info *GrokMediaRequestInfo) error {
	if info == nil {
		return nil
	}
	for _, field := range []string{
		"first_frame", "first_frame_image", "last_frame", "last_frame_image",
		"input_reference", "image", "images", "image_url", "reference_image", "reference_images",
	} {
		val := gjson.GetBytes(body, field)
		if !val.Exists() || val.Type == gjson.Null {
			continue
		}
		if val.IsArray() {
			for _, item := range val.Array() {
				hasVid, err := inspectJSONVideoValue(item.Get("video_url"))
				if err != nil {
					return err
				}
				if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "video_url") || hasVid {
					info.HasInputVideo = true
					continue
				}
				if u := extractGrokMediaImageURL(item); u != "" {
					info.InputImageCount++
					info.InputImageURLs = append(info.InputImageURLs, u)
				}
			}
			continue
		}
		hasVid, err := inspectJSONVideoValue(val.Get("video_url"))
		if err != nil {
			return err
		}
		if strings.EqualFold(strings.TrimSpace(val.Get("type").String()), "video_url") || hasVid {
			info.HasInputVideo = true
			continue
		}
		if u := extractGrokMediaImageURL(val); u != "" {
			info.InputImageCount++
			info.InputImageURLs = append(info.InputImageURLs, u)
		}
	}
	for _, field := range []string{"video", "video_url", "reference_video", "base_video", "input_video", "reference_videos"} {
		hasVid, err := inspectJSONVideoValue(gjson.GetBytes(body, field))
		if err != nil {
			return err
		}
		if hasVid {
			info.HasInputVideo = true
		}
	}
	return nil
}

// H3 uses the OpenAI Videos protocol (JSON or multipart/form-data), not MiniMax's
// native video API. Keep the original payload so frame/reference media and future
// fields survive untouched.
func ParseMiniMaxH3Request(body []byte) (GrokMediaRequestInfo, error) {
	return ParseMiniMaxH3RequestWithContentType("application/json", body)
}

func ParseMiniMaxH3RequestWithContentType(contentType string, body []byte) (GrokMediaRequestInfo, error) {
	if mediaType, params, err := mime.ParseMediaType(contentType); err == nil && mediaType == "multipart/form-data" {
		return parseMiniMaxH3MultipartRequest(params["boundary"], body)
	}
	info := GrokMediaRequestInfo{N: 1, Resolution: VideoBillingResolution768P}
	if !validJSON(body) || !gjson.ParseBytes(body).IsObject() {
		return info, fmt.Errorf("request body must be a JSON object")
	}
	model, prompt, seconds := gjson.GetBytes(body, "model"), gjson.GetBytes(body, "prompt"), gjson.GetBytes(body, "seconds")
	if model.Type != gjson.String || strings.TrimSpace(model.String()) == "" {
		return info, fmt.Errorf("model is required")
	}
	if prompt.Type != gjson.String || strings.TrimSpace(prompt.String()) == "" || utf8.RuneCountInString(prompt.String()) > 7000 {
		return info, fmt.Errorf("prompt must contain 1 to 7000 characters")
	}
	duration := 0
	if seconds.Exists() && seconds.Type != gjson.Null {
		switch seconds.Type {
		case gjson.String:
			if strings.TrimSpace(seconds.String()) == "" {
				return info, fmt.Errorf("seconds must be an integer from 1 to %d", MiniMaxH3VideoBillingMaxDurationSeconds)
			}
			parsed, err := parseMiniMaxH3SecondsString(seconds.String())
			if err != nil {
				return info, err
			}
			duration = parsed
		case gjson.Number:
			f := seconds.Float()
			if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) || f < 1 || f > float64(MiniMaxH3VideoBillingMaxDurationSeconds) {
				return info, fmt.Errorf("seconds must be an integer from 1 to %d", MiniMaxH3VideoBillingMaxDurationSeconds)
			}
			duration = int(f)
		default:
			return info, fmt.Errorf("seconds must be an integer from 1 to %d", MiniMaxH3VideoBillingMaxDurationSeconds)
		}
	}
	// H3 creates one task/video. Reject batching fields rather than undercharge.
	if n := gjson.GetBytes(body, "n"); n.Exists() && (n.Type != gjson.Number || n.Float() != 1) {
		return info, fmt.Errorf("MiniMax-H3 supports one video per request")
	}
	info.Model, info.Prompt, info.DurationSeconds = strings.TrimSpace(model.String()), prompt.String(), duration

	var resPreErr error
	sizeRaw, err := parseMiniMaxH3OptionalStringField(gjson.GetBytes(body, "size"), "size")
	if err != nil && resPreErr == nil {
		resPreErr = err
	}
	metaResRaw, err := parseMiniMaxH3OptionalStringField(gjson.GetBytes(body, "metadata.resolution"), "metadata.resolution")
	if err != nil && resPreErr == nil {
		resPreErr = err
	}
	resRaw, err := parseMiniMaxH3OptionalStringField(gjson.GetBytes(body, "resolution"), "resolution")
	if err != nil && resPreErr == nil {
		resPreErr = err
	}
	info.Size = strings.TrimSpace(sizeRaw)
	info.Resolution, info.ResolutionErr = resolveMiniMaxH3ResolutionSources([]miniMaxH3ResolutionCandidate{
		{source: "size", raw: sizeRaw, normalizer: normalizeMiniMaxH3Size},
		{source: "metadata.resolution", raw: metaResRaw, normalizer: normalizeMiniMaxH3ResolutionField},
		{source: "resolution", raw: resRaw, normalizer: normalizeMiniMaxH3ResolutionField},
	}, resPreErr)

	info.WithAudio = parseVideoWithAudioFlag(body)
	if err := collectMiniMaxH3MetadataContent(gjson.GetBytes(body, "metadata"), &info); err != nil {
		return info, err
	}
	if err := collectMiniMaxH3TopLevelMedia(body, &info); err != nil {
		return info, err
	}
	return info, nil
}

func parseMiniMaxH3MultipartRequest(boundary string, body []byte) (GrokMediaRequestInfo, error) {
	info := GrokMediaRequestInfo{N: 1, Resolution: VideoBillingResolution768P}
	if strings.TrimSpace(boundary) == "" {
		return info, fmt.Errorf("invalid multipart/form-data boundary")
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	var modelVal, promptVal, secondsVal, nVal string
	var sizeVals, resVals []string
	var metaResRaw string
	var resPreErr error
	hasModel, hasPrompt, hasSeconds, hasN, hasMetadata := false, false, false, false, false
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return info, fmt.Errorf("invalid multipart/form-data body")
		}
		name := strings.TrimSpace(part.FormName())
		fileName := strings.TrimSpace(part.FileName())
		partCT := strings.ToLower(strings.TrimSpace(part.Header.Get("Content-Type")))
		if fileName != "" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			if strings.HasPrefix(partCT, "video/") || isMiniMaxH3VideoUploadField(name) || isVideoFileExtension(fileName) {
				info.HasInputVideo = true
			} else if strings.HasPrefix(partCT, "image/") || isMiniMaxH3ImageUploadField(name) || isImageFileExtension(fileName) {
				info.InputImageCount++
			}
			continue
		}
		lowerName := strings.ToLower(name)
		switch {
		case name == "model" || name == "prompt" || name == "seconds" || name == "size" || name == "resolution" || name == "n":
			raw, readErr := io.ReadAll(io.LimitReader(part, miniMaxH3MaxMultipartFieldBytes+1))
			_ = part.Close()
			if readErr != nil || len(raw) > miniMaxH3MaxMultipartFieldBytes {
				return info, fmt.Errorf("multipart field %q is invalid or too large", name)
			}
			val := string(raw)
			switch name {
			case "model":
				trimmed := strings.TrimSpace(val)
				if hasModel && trimmed != modelVal {
					return info, ErrDuplicateModelField
				}
				modelVal, hasModel = trimmed, true
			case "prompt":
				if hasPrompt {
					return info, fmt.Errorf("duplicate prompt field is not allowed")
				}
				promptVal, hasPrompt = val, true
			case "seconds":
				if hasSeconds {
					return info, fmt.Errorf("duplicate seconds field is not allowed")
				}
				secondsVal, hasSeconds = val, true
			case "size":
				if trimmed := strings.TrimSpace(val); trimmed != "" {
					sizeVals = append(sizeVals, trimmed)
				}
			case "resolution":
				if trimmed := strings.TrimSpace(val); trimmed != "" {
					resVals = append(resVals, trimmed)
				}
			case "n":
				if hasN {
					return info, fmt.Errorf("duplicate n field is not allowed")
				}
				nVal, hasN = strings.TrimSpace(val), true
			}
		case name == "metadata":
			if hasMetadata {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				return info, fmt.Errorf("duplicate metadata field is not allowed")
			}
			hasMetadata = true
			raw, readErr := io.ReadAll(io.LimitReader(part, miniMaxH3MaxMultipartMetadataBytes+1))
			_ = part.Close()
			if readErr != nil || len(raw) > miniMaxH3MaxMultipartMetadataBytes {
				return info, fmt.Errorf("multipart field %q is invalid or too large", name)
			}
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) > 0 && validJSON(trimmed) {
				parsed := gjson.ParseBytes(trimmed)
				if parsed.IsObject() {
					mr, mrErr := parseMiniMaxH3OptionalStringField(parsed.Get("resolution"), "metadata.resolution")
					if mrErr != nil && resPreErr == nil {
						resPreErr = mrErr
					}
					metaResRaw = mr
					if err := collectMiniMaxH3MetadataContent(parsed, &info); err != nil {
						return info, err
					}
				}
			}
		case lowerName == "generate_audio" || lowerName == "with_audio" || lowerName == "audio" || lowerName == "sound":
			raw, readErr := io.ReadAll(io.LimitReader(part, miniMaxH3MaxMultipartFieldBytes+1))
			_ = part.Close()
			if readErr == nil && len(raw) <= miniMaxH3MaxMultipartFieldBytes {
				if parseVideoAudioString(string(raw)) {
					info.WithAudio = true
				}
			}
		case isMiniMaxH3VideoUploadField(lowerName) || strings.HasPrefix(partCT, "video/"):
			raw, readErr := io.ReadAll(io.LimitReader(part, miniMaxH3MaxMultipartFieldBytes+1))
			_ = part.Close()
			if strings.HasPrefix(partCT, "video/") || (readErr == nil && strings.TrimSpace(string(raw)) != "") {
				info.HasInputVideo = true
			}
		case isMiniMaxH3ImageUploadField(lowerName) || strings.HasPrefix(partCT, "image/"):
			if strings.HasPrefix(partCT, "image/") {
				_, _ = io.Copy(io.Discard, part)
				_ = part.Close()
				info.InputImageCount++
				continue
			}
			raw, readErr := io.ReadAll(io.LimitReader(part, miniMaxH3MaxMultipartMetadataBytes+1))
			_ = part.Close()
			if readErr != nil || len(raw) > miniMaxH3MaxMultipartMetadataBytes {
				return info, fmt.Errorf("multipart field %q is invalid or too large", name)
			}
			val := strings.TrimSpace(string(raw))
			if val == "" {
				continue
			}
			if (strings.HasPrefix(val, "[") || strings.HasPrefix(val, "{") || strings.HasPrefix(val, "\"")) && validJSONStringBytes(val) {
				parsed := gjson.Parse(val)
				if parsed.IsArray() {
					for _, item := range parsed.Array() {
						hasVid, vidErr := inspectJSONVideoValue(item.Get("video_url"))
						if vidErr != nil {
							return info, vidErr
						}
						if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "video_url") || hasVid {
							info.HasInputVideo = true
							continue
						}
						if u := extractGrokMediaImageURL(item); u != "" {
							info.InputImageCount++
							info.InputImageURLs = append(info.InputImageURLs, u)
						}
					}
				} else {
					hasVid, vidErr := inspectJSONVideoValue(parsed.Get("video_url"))
					if vidErr != nil {
						return info, vidErr
					}
					if strings.EqualFold(strings.TrimSpace(parsed.Get("type").String()), "video_url") || hasVid {
						info.HasInputVideo = true
					} else if u := extractGrokMediaImageURL(parsed); u != "" {
						info.InputImageCount++
						info.InputImageURLs = append(info.InputImageURLs, u)
					}
				}
			} else {
				info.InputImageCount++
				info.InputImageURLs = append(info.InputImageURLs, val)
			}
		default:
			// Unknown passthrough parts are streamed to io.Discard without buffering;
			// overall request size is enforced by RequestBodyLimit (MaxBodySize).
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
		}
	}
	if !hasModel || modelVal == "" {
		return info, fmt.Errorf("model is required")
	}
	if strings.TrimSpace(promptVal) == "" || utf8.RuneCountInString(promptVal) > 7000 {
		return info, fmt.Errorf("prompt must contain 1 to 7000 characters")
	}
	duration := 0
	if hasSeconds {
		if strings.TrimSpace(secondsVal) == "" {
			return info, fmt.Errorf("seconds must be an integer from 1 to %d", MiniMaxH3VideoBillingMaxDurationSeconds)
		}
		parsed, err := parseMiniMaxH3SecondsString(secondsVal)
		if err != nil {
			return info, err
		}
		duration = parsed
	}
	if hasN && nVal != "1" {
		return info, fmt.Errorf("MiniMax-H3 supports one video per request")
	}

	candidates := make([]miniMaxH3ResolutionCandidate, 0, len(sizeVals)+len(resVals)+1)
	for _, sv := range sizeVals {
		candidates = append(candidates, miniMaxH3ResolutionCandidate{source: "size", raw: sv, normalizer: normalizeMiniMaxH3Size})
	}
	candidates = append(candidates, miniMaxH3ResolutionCandidate{source: "metadata.resolution", raw: metaResRaw, normalizer: normalizeMiniMaxH3ResolutionField})
	for _, rv := range resVals {
		candidates = append(candidates, miniMaxH3ResolutionCandidate{source: "resolution", raw: rv, normalizer: normalizeMiniMaxH3ResolutionField})
	}
	info.Model, info.Prompt, info.DurationSeconds = modelVal, promptVal, duration
	if len(sizeVals) > 0 {
		info.Size = sizeVals[0]
	}
	info.Resolution, info.ResolutionErr = resolveMiniMaxH3ResolutionSources(candidates, resPreErr)
	return info, nil
}

func rewriteMiniMaxH3MultipartModel(contentType string, body []byte, newModel string) ([]byte, string, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" || strings.TrimSpace(params["boundary"]) == "" {
		return body, contentType, nil
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var out bytes.Buffer
	writer := multipart.NewWriter(&out)
	replaced := false
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("invalid multipart/form-data body")
		}
		if part.FileName() == "" && part.FormName() == "model" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			if !replaced {
				if writeErr := writer.WriteField("model", newModel); writeErr != nil {
					return nil, "", writeErr
				}
				replaced = true
			}
			continue
		}
		dst, createErr := writer.CreatePart(part.Header)
		if createErr != nil {
			_ = part.Close()
			return nil, "", createErr
		}
		_, copyErr := io.Copy(dst, part)
		_ = part.Close()
		if copyErr != nil {
			return nil, "", copyErr
		}
	}
	if !replaced {
		if err := writer.WriteField("model", newModel); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return out.Bytes(), writer.FormDataContentType(), nil
}

// Reuse the group's versioned media JSONB with precedence:
//  1. request_<seconds>s / per_request (highest)
//  2. output resolution per-second key (480p / 768p / 1080p)
//  3. per_second fallback
//  4. reject before upstream (never silently bill $0; explicit 0 is free).
func miniMaxH3RequestSeconds(key string) (int, bool) {
	if !strings.HasPrefix(key, "request_") || !strings.HasSuffix(key, "s") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(key, "request_"), "s"))
	return n, err == nil && n >= 1 && n <= MiniMaxH3VideoBillingMaxDurationSeconds && key == fmt.Sprintf("request_%ds", n)
}

func isValidMiniMaxH3Price(price float64) bool {
	return !math.IsNaN(price) && !math.IsInf(price, 0) && price >= 0
}

// QuoteMiniMaxH3VideoForRequest validates resolution conflicts/unknowns when the
// group configures resolution-tiered pricing, then quotes the base video cost.
func QuoteMiniMaxH3VideoForRequest(prices map[string]map[string]float64, info GrokMediaRequestInfo) (float64, error) {
	if MiniMaxH3HasResolutionPricing(prices) && info.ResolutionErr != nil {
		return 0, info.ResolutionErr
	}
	return QuoteMiniMaxH3Video(prices, info.DurationSeconds, info.Resolution)
}

func QuoteMiniMaxH3Video(prices map[string]map[string]float64, seconds int, resolution string) (float64, error) {
	if seconds < 0 || seconds > MiniMaxH3VideoBillingMaxDurationSeconds {
		return 0, fmt.Errorf("seconds must be between 1 and %d", MiniMaxH3VideoBillingMaxDurationSeconds)
	}
	rawTariff := miniMaxH3TariffFromPrices(prices)
	if len(rawTariff) == 0 {
		return 0, fmt.Errorf("MiniMax-H3 video is disabled or its group price is not configured")
	}

	// Build deterministic normalized view (sorted keys) while rejecting any invalid
	// non-finite or negative price on matched entries.
	rawKeys := make([]string, 0, len(rawTariff))
	for k := range rawTariff {
		rawKeys = append(rawKeys, k)
	}
	sort.Strings(rawKeys)

	tariff := make(map[string]float64, len(rawTariff))
	var fixedDurations []int
	hasResolutionTier := false
	for _, rawKey := range rawKeys {
		normKey := strings.ToLower(strings.TrimSpace(rawKey))
		if !isValidMiniMaxH3TariffKey(normKey) {
			continue
		}
		price := rawTariff[rawKey]
		if !isValidMiniMaxH3Price(price) {
			return 0, fmt.Errorf("invalid MiniMax-H3 group video price for %q", rawKey)
		}
		tariff[normKey] = price
		if dur, ok := miniMaxH3RequestSeconds(normKey); ok {
			fixedDurations = append(fixedDurations, dur)
		}
		if isMiniMaxH3ResolutionKey(normKey) {
			hasResolutionTier = true
		}
	}
	if len(tariff) == 0 {
		return 0, fmt.Errorf("invalid MiniMax-H3 group video price")
	}

	// 1. Exact fixed-duration request_<seconds>s, then flat per_request.
	if seconds >= 1 {
		if price, ok := tariff[fmt.Sprintf("request_%ds", seconds)]; ok {
			return price, nil
		}
	}
	if price, ok := tariff[MiniMaxH3PerRequest]; ok {
		return price, nil
	}

	// 2. Output resolution per-second tier (480p / 768p / 1080p; default 768p).
	normRes := NormalizeMiniMaxH3ResolutionOrDefault(resolution)
	if price, ok := tariff[normRes]; ok {
		if seconds < 1 {
			return 0, fmt.Errorf("seconds must be between 1 and %d for per-second video pricing", MiniMaxH3VideoBillingMaxDurationSeconds)
		}
		total := decimal.NewFromFloat(price).Mul(decimal.NewFromInt(int64(seconds))).InexactFloat64()
		if math.IsNaN(total) || math.IsInf(total, 0) {
			return 0, fmt.Errorf("invalid MiniMax-H3 group video price")
		}
		return total, nil
	}

	// 3. Generic per_second fallback.
	if price, ok := tariff[MiniMaxH3PerSecond]; ok {
		if seconds < 1 {
			return 0, fmt.Errorf("seconds must be between 1 and %d for per-second video pricing", MiniMaxH3VideoBillingMaxDurationSeconds)
		}
		total := decimal.NewFromFloat(price).Mul(decimal.NewFromInt(int64(seconds))).InexactFloat64()
		if math.IsNaN(total) || math.IsInf(total, 0) {
			return 0, fmt.Errorf("invalid MiniMax-H3 group video price")
		}
		return total, nil
	}

	// 4. Unmatched -> explicit rejection before upstream.
	if len(fixedDurations) > 0 && !hasResolutionTier {
		sort.Ints(fixedDurations)
		if len(fixedDurations) == 1 {
			return 0, fmt.Errorf("this group's per-request video price requires seconds=\"%d\"", fixedDurations[0])
		}
		allowed := make([]string, 0, len(fixedDurations))
		for _, d := range fixedDurations {
			allowed = append(allowed, fmt.Sprintf("\"%d\"", d))
		}
		return 0, fmt.Errorf("this group's per-request video price requires seconds in [%s]", strings.Join(allowed, ", "))
	}
	if hasResolutionTier {
		return 0, fmt.Errorf("MiniMax-H3 group video price is not configured for resolution %q", normRes)
	}
	return 0, fmt.Errorf("invalid MiniMax-H3 group video price")
}

func buildMiniMaxH3URL(base string, endpoint GrokMediaEndpoint, taskID string) (string, error) {
	base = strings.TrimRight(base, "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	base += "/videos"
	if endpoint != MiniMaxH3EndpointCreate {
		if err := validateUpstreamPathSegment("MiniMax-H3 task ID", taskID); err != nil || strings.TrimSpace(taskID) == "" {
			return "", fmt.Errorf("invalid MiniMax-H3 task ID")
		}
		base += "/" + taskID
		if endpoint == MiniMaxH3EndpointContent {
			base += "/content"
		}
	}
	return base, nil
}

func validMiniMaxH3OutputURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}

func isMiniMaxH3ContentRedirect(statusCode int) bool {
	return statusCode == http.StatusFound || statusCode == http.StatusSeeOther || statusCode == http.StatusTemporaryRedirect
}

func (s *OpenAIGatewayService) ForwardMiniMaxH3(ctx context.Context, c *gin.Context, account *Account, endpoint GrokMediaEndpoint, taskID string, body []byte) (*OpenAIForwardResult, error) {
	return s.ForwardMiniMaxH3WithContentType(ctx, c, account, endpoint, taskID, body, "")
}

func (s *OpenAIGatewayService) ForwardMiniMaxH3WithContentType(ctx context.Context, c *gin.Context, account *Account, endpoint GrokMediaEndpoint, taskID string, body []byte, contentType string) (*OpenAIForwardResult, error) {
	if account == nil || !endpoint.IsMiniMaxH3() || !account.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityMiniMaxH3) {
		return nil, fmt.Errorf("MiniMax-H3 requires a MiniMax pay-as-you-go API key account with a custom base URL")
	}
	base, err := s.validateUpstreamBaseURL(account.GetCredential("base_url"))
	if err != nil {
		return nil, err
	}
	target, err := buildMiniMaxH3URL(base, endpoint, strings.TrimPrefix(taskID, "minimax-h3:"))
	if err != nil {
		return nil, err
	}
	method := http.MethodGet
	upstreamContentType := "application/json"
	result := &OpenAIForwardResult{ResponseID: taskID}
	if endpoint == MiniMaxH3EndpointCreate {
		info, err := ParseMiniMaxH3RequestWithContentType(contentType, body)
		if err != nil {
			return nil, err
		}
		mediaType, _, _ := mime.ParseMediaType(contentType)
		isMultipart := mediaType == "multipart/form-data"
		effectiveModel := info.Model
		// compositeTargetPlatformMiddleware rewrites JSON bodies only; apply its
		// upstream_model alias here for multipart/form-data requests too (#720).
		if isMultipart {
			if resolved, ok := ResolvedUpstreamModelFromContext(ctx); ok && resolved != "" {
				effectiveModel = resolved
			}
		}
		upstreamModel := strings.TrimSpace(account.GetMappedModel(effectiveModel))
		if upstreamModel == "" {
			upstreamModel = effectiveModel
		}
		result.Model, result.BillingModel, result.UpstreamModel = info.Model, info.Model, upstreamModel
		result.VideoResolution, result.VideoDurationSeconds = info.Resolution, info.DurationSeconds
		if isMultipart {
			if upstreamModel != info.Model {
				body, upstreamContentType, err = rewriteMiniMaxH3MultipartModel(contentType, body, upstreamModel)
				if err != nil {
					return nil, err
				}
			} else {
				upstreamContentType = contentType
			}
		} else {
			body, err = sjson.SetBytes(body, "model", result.UpstreamModel)
			if err != nil {
				return nil, err
			}
		}
		method = http.MethodPost
	}
	token := strings.TrimSpace(account.GetCredential("api_key"))
	if token == "" {
		return nil, fmt.Errorf("MiniMax-H3 account missing api_key")
	}
	started := time.Now()
	// Never follow credential-bearing redirects, including same-host redirects.
	upstreamCtx, releaseCtx := detachUpstreamContext(ctx)
	defer releaseCtx()
	req, err := http.NewRequestWithContext(WithHTTPUpstreamRedirectsDisabled(upstreamCtx), method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", upstreamContentType)
	req.Header.Set("Accept", "application/json")
	proxy, err := ResolveAccountProxyURL(ctx, account, s.proxyRepository())
	if err != nil {
		return nil, fmt.Errorf("resolve account proxy: %w", err)
	}
	if endpoint == MiniMaxH3EndpointCreate {
		if owner, ok := grokVideoBindOwnerFrom(ctx); ok && owner.OnRequestStarted != nil {
			owner.OnRequestStarted()
		}
	}
	SetActualOpenAIUpstreamEndpoint(c, "/v1/videos")
	req = applySelfOperatedAccountOutboundGuard(req, account)
	resp, err := s.httpUpstream.Do(req, proxy, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(started).Milliseconds())
	if err != nil {
		return nil, fmt.Errorf("MiniMax-H3 upstream transport failed")
	}
	defer func() { _ = resp.Body.Close() }()
	result.Duration, result.ResponseHeaders = time.Since(started), resp.Header.Clone()
	if endpoint == MiniMaxH3EndpointContent && isMiniMaxH3ContentRedirect(resp.StatusCode) {
		location := resp.Header.Get("Location")
		if !validMiniMaxH3OutputURL(location) {
			return nil, fmt.Errorf("MiniMax-H3 content response has an invalid output URL")
		}
		result.VideoCount = 1
		return s.forwardVideoProviderContent(upstreamCtx, c, account, location, result)
	}
	if endpoint == MiniMaxH3EndpointContent && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusRequestedRangeNotSatisfiable) {
		mediaType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
		if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
			if !strings.HasPrefix(mediaType, "video/") && mediaType != "application/octet-stream" {
				return nil, fmt.Errorf("video content response is not video data")
			}
			result.VideoCount = 1
		}
		if err := runGrokMediaBeforePublish(ctx, result); err != nil {
			return nil, err
		}
		c.Header("Cache-Control", "private, no-store")
		if err := writeGrokMediaContentResponse(c, resp); err != nil {
			return nil, err
		}
		return result, nil
	}
	responseBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, err
	}
	// An ambiguous POST must never become an automatic account-switch retry.
	if resp.StatusCode >= 300 {
		if endpoint == MiniMaxH3EndpointCreate && resp.StatusCode >= 400 {
			if err := rejectVideoProviderCreate(ctx); err != nil {
				return nil, err
			}
		}
		return nil, writeVideoProviderError(c, resp)
	}
	if !gjson.ValidBytes(responseBody) || !gjson.ParseBytes(responseBody).IsObject() {
		return nil, fmt.Errorf("invalid MiniMax-H3 response")
	}
	switch endpoint {
	case MiniMaxH3EndpointCreate:
		id := gjson.GetBytes(responseBody, "id").String()
		if id == "" {
			id = gjson.GetBytes(responseBody, "task_id").String()
		}
		if _, err := buildMiniMaxH3URL(base, MiniMaxH3EndpointStatus, id); err != nil {
			return nil, err
		}
		result.ResponseID = MiniMaxH3TaskKey(id)
		if err := s.acceptVideoProviderTask(ctx, account, result); err != nil {
			return nil, err
		}
	case MiniMaxH3EndpointStatus:
		result.VideoStatus = strings.ToLower(strings.TrimSpace(gjson.GetBytes(responseBody, "status").String()))
		metaURL := gjson.GetBytes(responseBody, "metadata.url")
		if result.VideoStatus == "completed" {
			// Accept both relays returning a valid HTTPS metadata.url and standard
			// OpenAI Videos responses (object="video") where metadata.url is absent
			// and media is retrieved via /content (#720). A present empty/null/invalid
			// metadata.url must never fall back to billing.
			if (metaURL.Type == gjson.String && validMiniMaxH3OutputURL(metaURL.String())) ||
				(!metaURL.Exists() && gjson.GetBytes(responseBody, "object").String() == "video") {
				result.VideoCount = 1
				// Extract top-level usage.input_seconds for reference-video billing
				// (#1505) without stripping it from the client response.
				result.VideoInputSeconds = parseVideoUsageInputSeconds(responseBody)
			}
		}
		if metaURL.Type == gjson.String && metaURL.String() != "" {
			responseBody, err = sjson.SetBytes(responseBody, "metadata.url", videoProviderContentProxyURL(VideoProviderMiniMaxH3, taskID))
			if err != nil {
				return nil, err
			}
		}
	}
	if err := runGrokMediaBeforePublish(ctx, result); err != nil {
		return nil, err
	}
	c.Header("Cache-Control", "private, no-store")
	writeGrokMediaResponse(c, resp, responseBody, s.responseHeaderFilter)
	return result, nil
}
