package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/imroc/req/v3"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAIImagesGenerationsEndpoint = "/v1/images/generations"
	openAIImagesEditsEndpoint       = "/v1/images/edits"

	openAIImagesGenerationsURL = "https://api.openai.com/v1/images/generations"
	openAIImagesEditsURL       = "https://api.openai.com/v1/images/edits"

	openAIChatGPTStartURL                  = "https://chatgpt.com/"
	openAIChatGPTFilesURL                  = "https://chatgpt.com/backend-api/files"
	openAIImageBackendUserAgent            = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	openAIImageMaxDownloadBytes            = 20 << 20 // 20MB per image download
	openAIImageMaxUploadPartSize           = 20 << 20 // 20MB per multipart upload part
	openAIImagesResponsesMainModel         = "gpt-5.6-luna"
	openAIImagesVerbatimPromptInstructions = "When invoking the image_generation tool, use the user's image prompt verbatim. Do not rewrite, expand, summarize, embellish, translate, normalize punctuation, or add or remove visual details or constraints. Preserve the original language, wording, capitalization, quotes, and punctuation exactly."
)

// openAIImagesResponsesMainModelValue selects the Responses driver independently
// of the image_generation tool model. An environment override lets operators
// recover from upstream model retirement without rebuilding the gateway.
func openAIImagesResponsesMainModelValue() string {
	if model := strings.TrimSpace(os.Getenv("SUB2API_IMAGES_MAIN_MODEL")); model != "" {
		return model
	}
	return openAIImagesResponsesMainModel
}

type OpenAIImagesCapability string

const (
	OpenAIImagesCapabilityBasic  OpenAIImagesCapability = "images-basic"
	OpenAIImagesCapabilityNative OpenAIImagesCapability = "images-native"
	OpenAIImagesCapabilityAPIKey OpenAIImagesCapability = "images-apikey"
)

type OpenAIImagesUpload struct {
	FieldName   string
	FileName    string
	ContentType string
	Data        []byte
	Width       int
	Height      int
}

type openAIImagesInputRef struct {
	URL    string
	Upload *OpenAIImagesUpload
}

type OpenAIImagesRequest struct {
	Endpoint           string
	ContentType        string
	Multipart          bool
	Model              string
	ExplicitModel      bool
	Prompt             string
	Stream             bool
	N                  int
	Size               string
	ExplicitSize       bool
	SizeTier           string
	ResponseFormat     string
	Quality            string
	Complexity         string
	Background         string
	OutputFormat       string
	Moderation         string
	InputFidelity      string
	Style              string
	OutputCompression  *int
	PartialImages      *int
	FrameCount         *int
	FrameDurationMS    *int
	HasMask            bool
	HasNativeOptions   bool
	RequiredCapability OpenAIImagesCapability
	InputImageURLs     []string
	MaskImageURL       string
	Uploads            []OpenAIImagesUpload
	MaskUpload         *OpenAIImagesUpload
	orderedInputs      []openAIImagesInputRef
	Body               []byte
	bodyHash           string
	// extraModelPrefixes 记录解析时的 gateway.openai_images_extra_model_prefixes，
	// 供 RequiredCapabilityForModel 在渠道映射后继续识别厂商生图模型。
	extraModelPrefixes []string
}

// orderedInputImageURLs returns all input images as URLs/data-URIs in the exact
// order they appeared in the inbound request (preserving mixed multipart upload
// and URL ordering). For struct literals constructed directly in tests without
// going through the parser, it falls back to InputImageURLs followed by Uploads.
func (r *OpenAIImagesRequest) orderedInputImageURLs() ([]string, error) {
	if r == nil {
		return nil, nil
	}
	if len(r.orderedInputs) > 0 {
		out := make([]string, 0, len(r.orderedInputs))
		for _, item := range r.orderedInputs {
			if item.Upload != nil {
				dataURL, err := openAIImageUploadToDataURL(*item.Upload)
				if err != nil {
					return nil, err
				}
				out = append(out, dataURL)
				continue
			}
			if trimmed := strings.TrimSpace(item.URL); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, nil
	}
	out := make([]string, 0, len(r.InputImageURLs)+len(r.Uploads))
	for _, imageURL := range r.InputImageURLs {
		if trimmed := strings.TrimSpace(imageURL); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	for _, upload := range r.Uploads {
		dataURL, err := openAIImageUploadToDataURL(upload)
		if err != nil {
			return nil, err
		}
		out = append(out, dataURL)
	}
	return out, nil
}

func (r *OpenAIImagesRequest) ModerationBody() []byte {
	if r == nil {
		return nil
	}
	payload := map[string]any{}
	if prompt := strings.TrimSpace(r.Prompt); prompt != "" {
		payload["prompt"] = prompt
	}
	images := r.moderationImages()
	if len(images) > 0 {
		payload["images"] = images
	}
	if len(payload) == 0 {
		return nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return body
}

func (r *OpenAIImagesRequest) moderationImages() []map[string]string {
	if r == nil {
		return nil
	}
	images := make([]map[string]string, 0, len(r.InputImageURLs)+len(r.Uploads)+1)
	for _, imageURL := range r.InputImageURLs {
		imageURL = strings.TrimSpace(imageURL)
		if imageURL != "" {
			images = append(images, map[string]string{"image_url": imageURL})
		}
	}
	for _, upload := range r.Uploads {
		if dataURL := upload.ModerationDataURL(); dataURL != "" {
			images = append(images, map[string]string{"image_url": dataURL})
		}
	}
	if maskURL := strings.TrimSpace(r.MaskImageURL); maskURL != "" {
		images = append(images, map[string]string{"image_url": maskURL})
	}
	if r.MaskUpload != nil {
		if dataURL := r.MaskUpload.ModerationDataURL(); dataURL != "" {
			images = append(images, map[string]string{"image_url": dataURL})
		}
	}
	return images
}

func (u OpenAIImagesUpload) ModerationDataURL() string {
	if len(u.Data) == 0 {
		return ""
	}
	contentType := strings.TrimSpace(u.ContentType)
	if contentType == "" {
		contentType = http.DetectContentType(u.Data)
	}
	if !strings.HasPrefix(strings.ToLower(contentType), "image/") {
		return ""
	}
	return fmt.Sprintf("data:%s;base64,%s", contentType, base64.StdEncoding.EncodeToString(u.Data))
}

func (r *OpenAIImagesRequest) IsEdits() bool {
	return r != nil && r.Endpoint == openAIImagesEditsEndpoint
}

func (r *OpenAIImagesRequest) HasInputImages() bool {
	return r != nil && (len(r.InputImageURLs) > 0 || len(r.Uploads) > 0)
}

func isOfficialOpenAIImagesBaseURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "api.openai.com")
}

func newOfficialOpenAIMultipartURLImagesError() *OpenAIImagesUpstreamError {
	return &OpenAIImagesUpstreamError{
		StatusCode: http.StatusBadRequest,
		ErrorType:  "invalid_request_error",
		Code:       "unsupported_multipart_image_url",
		Param:      "image",
		Message:    "official OpenAI multipart /v1/images/edits does not support URL text fields; use application/json with images[].image_url or upload image files",
	}
}

func (r *OpenAIImagesRequest) StickySessionSeed() string {
	if r == nil {
		return ""
	}
	parts := []string{
		"openai-images",
		strings.TrimSpace(r.Endpoint),
		strings.TrimSpace(r.Model),
		strings.TrimSpace(r.Size),
		strings.TrimSpace(r.Prompt),
	}
	seed := strings.Join(parts, "|")
	if strings.TrimSpace(r.Prompt) == "" && r.bodyHash != "" {
		seed += "|body=" + r.bodyHash
	}
	return seed
}

func (s *OpenAIGatewayService) ParseOpenAIImagesRequest(c *gin.Context, body []byte) (*OpenAIImagesRequest, error) {
	if c == nil || c.Request == nil {
		return nil, fmt.Errorf("missing request context")
	}
	endpoint := normalizeOpenAIImagesEndpointPath(c.Request.URL.Path)
	if endpoint == "" {
		return nil, fmt.Errorf("unsupported images endpoint")
	}

	contentType := strings.TrimSpace(c.GetHeader("Content-Type"))
	if requestmodel.ConflictingModelCandidates(requestmodel.FromBodyCandidates("", contentType, body)) {
		return nil, ErrDuplicateModelField
	}
	req := &OpenAIImagesRequest{
		Endpoint:    endpoint,
		ContentType: contentType,
		N:           1,
		Body:        body,
	}
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		req.bodyHash = hex.EncodeToString(sum[:8])
	}

	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && strings.EqualFold(mediaType, "multipart/form-data") {
		req.Multipart = true
		if parseErr := parseOpenAIImagesMultipartRequest(body, contentType, req); parseErr != nil {
			return nil, parseErr
		}
	} else {
		if len(body) == 0 {
			return nil, fmt.Errorf("request body is empty")
		}
		if !gjson.ValidBytes(body) {
			return nil, fmt.Errorf("failed to parse request body")
		}
		if parseErr := parseOpenAIImagesJSONRequest(body, req); parseErr != nil {
			return nil, parseErr
		}
	}

	applyOpenAIImagesDefaults(req)
	req.extraModelPrefixes = s.imagesExtraModelPrefixes()
	if err := validateCompatibleImagesModelWithExtras(req.Model, req.extraModelPrefixes); err != nil {
		return nil, err
	}
	req.SizeTier = normalizeOpenAIImageSizeTier(req.Size)
	req.RequiredCapability = classifyOpenAIImagesCapability(req)
	return req, nil
}

func parseOpenAIImagesJSONRequest(body []byte, req *OpenAIImagesRequest) error {
	if modelResult := gjson.GetBytes(body, "model"); modelResult.Exists() {
		req.Model = strings.TrimSpace(modelResult.String())
		req.ExplicitModel = req.Model != ""
	}
	req.Prompt = strings.TrimSpace(gjson.GetBytes(body, "prompt").String())

	if streamResult := gjson.GetBytes(body, "stream"); streamResult.Exists() {
		if streamResult.Type != gjson.True && streamResult.Type != gjson.False {
			return fmt.Errorf("invalid stream field type")
		}
		req.Stream = streamResult.Bool()
	}

	if nResult := gjson.GetBytes(body, "n"); nResult.Exists() {
		if nResult.Type != gjson.Number {
			return fmt.Errorf("invalid n field type")
		}
		req.N = int(nResult.Int())
		if req.N <= 0 {
			return fmt.Errorf("n must be greater than 0")
		}
	}

	if sizeResult := gjson.GetBytes(body, "size"); sizeResult.Exists() {
		req.Size = strings.TrimSpace(sizeResult.String())
		req.ExplicitSize = req.Size != ""
	}
	req.ResponseFormat = strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "response_format").String()))
	req.Quality = strings.TrimSpace(gjson.GetBytes(body, "quality").String())
	req.Complexity = strings.TrimSpace(gjson.GetBytes(body, "complexity").String())
	req.Background = strings.TrimSpace(gjson.GetBytes(body, "background").String())
	req.OutputFormat = strings.TrimSpace(gjson.GetBytes(body, "output_format").String())
	req.Moderation = strings.TrimSpace(gjson.GetBytes(body, "moderation").String())
	req.InputFidelity = strings.TrimSpace(gjson.GetBytes(body, "input_fidelity").String())
	req.Style = strings.TrimSpace(gjson.GetBytes(body, "style").String())
	if maskRaw := gjson.GetBytes(body, "mask"); maskRaw.Exists() && maskRaw.Type != gjson.Null {
		if maskRaw.Type != gjson.String || strings.TrimSpace(maskRaw.String()) != "" {
			req.HasMask = true
		}
	}
	if outputCompression := gjson.GetBytes(body, "output_compression"); outputCompression.Exists() {
		if outputCompression.Type != gjson.Number {
			return fmt.Errorf("invalid output_compression field type")
		}
		v := int(outputCompression.Int())
		req.OutputCompression = &v
	}
	if partialImages := gjson.GetBytes(body, "partial_images"); partialImages.Exists() {
		if partialImages.Type != gjson.Number {
			return fmt.Errorf("invalid partial_images field type")
		}
		v := int(partialImages.Int())
		req.PartialImages = &v
	}
	frameCount, hasFrameCount, err := parseOpenAIImagesJSONIntField(body, "frame_count")
	if err != nil {
		return err
	}
	if hasFrameCount {
		req.FrameCount = &frameCount
	}
	frameDuration, hasFrameDuration, err := parseOpenAIImagesJSONIntField(body, "frame_duration_ms")
	if err != nil {
		return err
	}
	if hasFrameDuration {
		req.FrameDurationMS = &frameDuration
	}
	if err := parseOpenAIImagesJSONImageRefs(body, req); err != nil {
		return err
	}
	if req.IsEdits() && len(req.InputImageURLs) == 0 {
		return fmt.Errorf("images[].image_url is required")
	}
	req.HasNativeOptions = hasOpenAINativeImageOptions(func(path string) bool {
		return gjson.GetBytes(body, path).Exists()
	})
	return nil
}

func parseOpenAIImagesJSONImageRefs(body []byte, req *OpenAIImagesRequest) error {
	for _, field := range []string{"images", "image", "reference_images", "input_images", "input_image"} {
		val := gjson.GetBytes(body, field)
		if !val.Exists() || val.Type == gjson.Null {
			continue
		}
		before := len(req.InputImageURLs)
		if err := appendOpenAIImagesJSONRefValue(val, field == "images", &req.InputImageURLs); err != nil {
			return err
		}
		for _, u := range req.InputImageURLs[before:] {
			req.orderedInputs = append(req.orderedInputs, openAIImagesInputRef{URL: u})
		}
	}
	if maskVal := gjson.GetBytes(body, "mask"); maskVal.Exists() && maskVal.Type != gjson.Null {
		maskURL, hasFileID := extractOpenAIImagesJSONImageRef(maskVal)
		if maskURL != "" {
			req.MaskImageURL = maskURL
			req.HasMask = true
		} else if hasFileID {
			return fmt.Errorf("mask.file_id is not supported (use mask.image_url instead)")
		}
	}
	return nil
}

var openAIImagesJSONAliasFields = []string{"image", "reference_images", "input_images", "input_image"}

// normalizeOpenAIImagesAPIKeyJSONImageRefs canonicalizes non-standard JSON
// reference-image aliases (e.g. reference_images, image, string images[],
// nested image_url.url, b64_json) into OpenAI's documented images[].image_url
// and mask.image_url shape before forwarding to an API-key upstream. Canonical
// bodies are returned byte-for-byte untouched.
func normalizeOpenAIImagesAPIKeyJSONImageRefs(body []byte, parsed *OpenAIImagesRequest) ([]byte, error) {
	if parsed == nil || parsed.Multipart || !gjson.ValidBytes(body) {
		return body, nil
	}
	needsImagesNorm := false
	if len(parsed.InputImageURLs) > 0 {
		for _, alias := range openAIImagesJSONAliasFields {
			if v := gjson.GetBytes(body, alias); v.Exists() && v.Type != gjson.Null {
				needsImagesNorm = true
				break
			}
		}
		if !needsImagesNorm {
			imagesVal := gjson.GetBytes(body, "images")
			if !imagesVal.Exists() || !imagesVal.IsArray() {
				needsImagesNorm = true
			} else {
				for _, item := range imagesVal.Array() {
					if !item.IsObject() || item.Get("image_url").Type != gjson.String || strings.TrimSpace(item.Get("image_url").String()) == "" {
						needsImagesNorm = true
						break
					}
				}
			}
		}
	}
	needsMaskNorm := false
	if strings.TrimSpace(parsed.MaskImageURL) != "" {
		maskVal := gjson.GetBytes(body, "mask")
		if !maskVal.IsObject() || maskVal.Get("image_url").Type != gjson.String || strings.TrimSpace(maskVal.Get("image_url").String()) == "" {
			needsMaskNorm = true
		}
	}
	if !needsImagesNorm && !needsMaskNorm {
		return body, nil
	}
	out := body
	var err error
	if needsImagesNorm {
		canonical := make([]map[string]string, 0, len(parsed.InputImageURLs))
		for _, u := range parsed.InputImageURLs {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				canonical = append(canonical, map[string]string{"image_url": trimmed})
			}
		}
		out, err = sjson.SetBytes(out, "images", canonical)
		if err != nil {
			return nil, fmt.Errorf("normalize image request images: %w", err)
		}
		for _, alias := range openAIImagesJSONAliasFields {
			if gjson.GetBytes(out, alias).Exists() {
				out, err = sjson.DeleteBytes(out, alias)
				if err != nil {
					return nil, fmt.Errorf("remove image request %s alias: %w", alias, err)
				}
			}
		}
	}
	if needsMaskNorm {
		out, err = sjson.SetBytes(out, "mask", map[string]string{"image_url": strings.TrimSpace(parsed.MaskImageURL)})
		if err != nil {
			return nil, fmt.Errorf("normalize image request mask: %w", err)
		}
	}
	return out, nil
}

func appendOpenAIImagesJSONRefValue(val gjson.Result, strictArrayOrRef bool, dst *[]string) error {
	switch {
	case val.IsArray():
		for _, item := range val.Array() {
			imageURL, hasFileID := extractOpenAIImagesJSONImageRef(item)
			if imageURL != "" {
				*dst = append(*dst, imageURL)
				continue
			}
			if hasFileID {
				return fmt.Errorf("images[].file_id is not supported (use images[].image_url instead)")
			}
		}
	case val.Type == gjson.String || val.IsObject():
		imageURL, hasFileID := extractOpenAIImagesJSONImageRef(val)
		if imageURL != "" {
			*dst = append(*dst, imageURL)
			return nil
		}
		if hasFileID {
			return fmt.Errorf("images[].file_id is not supported (use images[].image_url instead)")
		}
	default:
		if strictArrayOrRef {
			return fmt.Errorf("invalid images field type")
		}
	}
	return nil
}

func extractOpenAIImagesJSONImageRef(item gjson.Result) (string, bool) {
	if !item.Exists() || item.Type == gjson.Null {
		return "", false
	}
	if item.Type == gjson.String {
		return strings.TrimSpace(item.String()), false
	}
	if !item.IsObject() {
		return "", false
	}
	if nested := item.Get("image_url"); nested.Exists() && nested.Type != gjson.Null {
		switch {
		case nested.Type == gjson.String:
			if v := strings.TrimSpace(nested.String()); v != "" {
				return v, false
			}
		case nested.IsObject():
			if v := strings.TrimSpace(nested.Get("url").String()); v != "" {
				return v, false
			}
		}
	}
	if urlVal := item.Get("url"); urlVal.Type == gjson.String {
		if v := strings.TrimSpace(urlVal.String()); v != "" {
			return v, false
		}
	}
	if b64Val := item.Get("b64_json"); b64Val.Type == gjson.String {
		if raw := strings.TrimSpace(b64Val.String()); raw != "" {
			if strings.HasPrefix(strings.ToLower(raw), "data:") {
				return raw, false
			}
			mimeType := detectBase64ImageMIMEType(raw, "image/png")
			return "data:" + mimeType + ";base64," + raw, false
		}
	}
	if item.Get("file_id").Exists() && item.Get("file_id").Type != gjson.Null {
		return "", true
	}
	return "", false
}

func isOpenAIImagesMultipartImageField(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "image", "images", "reference_image", "reference_images", "input_image", "input_images":
		return true
	default:
		return strings.HasPrefix(lower, "image[") ||
			strings.HasPrefix(lower, "images[") ||
			strings.HasPrefix(lower, "reference_images[") ||
			strings.HasPrefix(lower, "input_images[")
	}
}

func detectBase64ImageMIMEType(rawB64 string, fallback string) string {
	trimmed := strings.TrimSpace(rawB64)
	if trimmed == "" {
		return fallback
	}
	// Decode up to 512 bytes (684 base64 chars, rounded to a multiple of 4) for http.DetectContentType.
	prefix := trimmed
	if len(prefix) > 768 {
		prefix = prefix[:768]
	}
	prefix = strings.ReplaceAll(prefix, "\r", "")
	prefix = strings.ReplaceAll(prefix, "\n", "")
	prefix = strings.ReplaceAll(prefix, " ", "")
	if rem := len(prefix) % 4; rem != 0 {
		prefix = prefix[:len(prefix)-rem]
	}
	if len(prefix) == 0 {
		return fallback
	}
	decoded, err := base64.StdEncoding.DecodeString(prefix)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(prefix, "="))
	}
	if err != nil || len(decoded) == 0 {
		return fallback
	}
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(decoded), ";")[0]))
	if strings.HasPrefix(detected, "image/") || detected == "application/pdf" {
		return detected
	}
	return fallback
}

func inferImageMIMETypeFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".avif":
		return "image/avif"
	default:
		return ""
	}
}

func multipartUploadFromRawBytes(fieldName, defaultBase, partContentType string, data []byte) (OpenAIImagesUpload, bool) {
	if len(data) == 0 {
		return OpenAIImagesUpload{}, false
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(partContentType, ";")[0]))
	if !strings.HasPrefix(ct, "image/") {
		sniffed := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
		if !strings.HasPrefix(sniffed, "image/") {
			return OpenAIImagesUpload{}, false
		}
		ct = sniffed
	}
	ext := ".png"
	switch ct {
	case "image/jpeg":
		ext = ".jpg"
	case "image/webp":
		ext = ".webp"
	case "image/gif":
		ext = ".gif"
	}
	return OpenAIImagesUpload{
		FieldName:   fieldName,
		FileName:    defaultBase + ext,
		ContentType: ct,
		Data:        data,
	}, true
}

// parseOpenAIImagesJSONIntField reads an optional integer field of a JSON image request.
// A JSON number is accepted as before. A JSON string that holds a plain decimal integer
// (for example "8") is accepted too: the upstream's own examples quote the GIF animation
// controls, and the multipart form path already parses them from text. Everything else
// (bool, null, object, array, a non-numeric string) is still rejected.
func parseOpenAIImagesJSONIntField(body []byte, field string) (int, bool, error) {
	result := gjson.GetBytes(body, field)
	if !result.Exists() {
		return 0, false, nil
	}
	switch result.Type {
	case gjson.Number:
		return int(result.Int()), true, nil
	case gjson.String:
		n, err := strconv.Atoi(strings.TrimSpace(result.String()))
		if err != nil {
			return 0, false, fmt.Errorf("invalid %s field value", field)
		}
		return n, true, nil
	default:
		return 0, false, fmt.Errorf("invalid %s field type", field)
	}
}

// normalizeOpenAIImagesAnimationFields turns GIF animation controls that arrived as quoted
// numbers ("frame_count":"8") into real JSON numbers before the body goes to an API-key
// upstream. The numeric form is what has been verified end to end, and a strict upstream
// may refuse the quoted one. Bodies that already carry numbers, and multipart forms (where
// every field is text anyway), are returned untouched.
func normalizeOpenAIImagesAnimationFields(body []byte, contentType string) ([]byte, error) {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && strings.EqualFold(mediaType, "multipart/form-data") {
		return body, nil
	}
	for _, field := range []string{"frame_count", "frame_duration_ms"} {
		value, present, err := parseOpenAIImagesJSONIntField(body, field)
		if err != nil {
			return nil, err
		}
		if !present || gjson.GetBytes(body, field).Type != gjson.String {
			continue
		}
		body, err = sjson.SetBytes(body, field, value)
		if err != nil {
			return nil, fmt.Errorf("rewrite image request %s: %w", field, err)
		}
	}
	return body, nil
}

func parseOpenAIImagesMultipartRequest(body []byte, contentType string, req *OpenAIImagesRequest) error {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return fmt.Errorf("invalid multipart content-type: %w", err)
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return fmt.Errorf("multipart boundary is required")
	}

	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read multipart body: %w", err)
		}
		name := strings.TrimSpace(part.FormName())
		if name == "" {
			_ = part.Close()
			continue
		}

		data, err := io.ReadAll(io.LimitReader(part, openAIImageMaxUploadPartSize+1))
		_ = part.Close()
		if err != nil {
			return fmt.Errorf("read multipart field %s: %w", name, err)
		}
		if int64(len(data)) > openAIImageMaxUploadPartSize {
			return fmt.Errorf("multipart field %s exceeds maximum size of %d bytes", name, openAIImageMaxUploadPartSize)
		}

		fileName := strings.TrimSpace(part.FileName())
		partContentType := strings.TrimSpace(part.Header.Get("Content-Type"))
		if fileName != "" {
			if strings.EqualFold(name, "mask") && len(data) > 0 {
				req.HasMask = true
				width, height := parseOpenAIImageDimensions(part.Header)
				maskUpload := OpenAIImagesUpload{
					FieldName:   name,
					FileName:    fileName,
					ContentType: partContentType,
					Data:        data,
					Width:       width,
					Height:      height,
				}
				req.MaskUpload = &maskUpload
			}
			if isOpenAIImagesMultipartImageField(name) {
				width, height := parseOpenAIImageDimensions(part.Header)
				upload := OpenAIImagesUpload{
					FieldName:   name,
					FileName:    fileName,
					ContentType: partContentType,
					Data:        data,
					Width:       width,
					Height:      height,
				}
				req.Uploads = append(req.Uploads, upload)
				uploadCopy := upload
				req.orderedInputs = append(req.orderedInputs, openAIImagesInputRef{Upload: &uploadCopy})
			}
			continue
		}

		if strings.EqualFold(name, "mask") || strings.EqualFold(name, "mask_image_url") {
			if upload, ok := multipartUploadFromRawBytes(name, "mask", partContentType, data); ok {
				req.HasMask = true
				req.MaskUpload = &upload
				continue
			}
			value := strings.TrimSpace(string(data))
			if value != "" {
				if (strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[") || strings.HasPrefix(value, "\"")) && gjson.Valid(value) {
					maskURL, hasFileID := extractOpenAIImagesJSONImageRef(gjson.Parse(value))
					if maskURL != "" {
						req.MaskImageURL = maskURL
						req.HasMask = true
					} else if hasFileID {
						return fmt.Errorf("mask.file_id is not supported (use mask.image_url instead)")
					}
				} else {
					req.MaskImageURL = value
					req.HasMask = true
				}
			}
			continue
		}
		if isOpenAIImagesMultipartImageField(name) || strings.EqualFold(name, "image_url") {
			if upload, ok := multipartUploadFromRawBytes(name, "image", partContentType, data); ok {
				req.Uploads = append(req.Uploads, upload)
				uploadCopy := upload
				req.orderedInputs = append(req.orderedInputs, openAIImagesInputRef{Upload: &uploadCopy})
				continue
			}
			value := strings.TrimSpace(string(data))
			if value != "" {
				if (strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{") || strings.HasPrefix(value, "\"")) && gjson.Valid(value) {
					before := len(req.InputImageURLs)
					if err := appendOpenAIImagesJSONRefValue(gjson.Parse(value), false, &req.InputImageURLs); err != nil {
						return err
					}
					for _, u := range req.InputImageURLs[before:] {
						req.orderedInputs = append(req.orderedInputs, openAIImagesInputRef{URL: u})
					}
				} else {
					req.InputImageURLs = append(req.InputImageURLs, value)
					req.orderedInputs = append(req.orderedInputs, openAIImagesInputRef{URL: value})
				}
			}
			continue
		}

		value := strings.TrimSpace(string(data))
		switch name {
		case "model":
			req.Model = value
			req.ExplicitModel = value != ""
		case "prompt":
			req.Prompt = value
		case "size":
			req.Size = value
			req.ExplicitSize = value != ""
		case "response_format":
			req.ResponseFormat = strings.ToLower(value)
		case "stream":
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid stream field value")
			}
			req.Stream = parsed
		case "n":
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return fmt.Errorf("n must be a positive integer")
			}
			req.N = n
		case "quality":
			req.Quality = value
			req.HasNativeOptions = true
		case "complexity":
			req.Complexity = value
			req.HasNativeOptions = true
		case "background":
			req.Background = value
			req.HasNativeOptions = true
		case "output_format":
			req.OutputFormat = value
			req.HasNativeOptions = true
		case "moderation":
			req.Moderation = value
			req.HasNativeOptions = true
		case "input_fidelity":
			req.InputFidelity = value
			req.HasNativeOptions = true
		case "style":
			req.Style = value
			req.HasNativeOptions = true
		case "output_compression":
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("invalid output_compression field value")
			}
			req.OutputCompression = &n
			req.HasNativeOptions = true
		case "partial_images":
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("invalid partial_images field value")
			}
			req.PartialImages = &n
			req.HasNativeOptions = true
		case "frame_count":
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("invalid frame_count field value")
			}
			req.FrameCount = &n
			req.HasNativeOptions = true
		case "frame_duration_ms":
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("invalid frame_duration_ms field value")
			}
			req.FrameDurationMS = &n
			req.HasNativeOptions = true
		default:
			if isOpenAINativeImageOption(name) && value != "" {
				req.HasNativeOptions = true
			}
		}
	}

	if len(req.Uploads) == 0 && len(req.InputImageURLs) == 0 && req.IsEdits() {
		return fmt.Errorf("image file is required")
	}
	return nil
}

func parseOpenAIImageDimensions(_ textproto.MIMEHeader) (int, int) {
	return 0, 0
}

func applyOpenAIImagesDefaults(req *OpenAIImagesRequest) {
	if req == nil {
		return
	}
	if req.N <= 0 {
		req.N = 1
	}
	if strings.TrimSpace(req.Model) != "" {
		req.Model = strings.TrimSpace(req.Model)
		return
	}
	req.Model = "gpt-image-2"
}

func isOpenAIImageGenerationModel(model string) bool {
	return IsGPTImageGenerationModel(model) || isGrokImageGenerationModel(model)
}

// IsGPTImageGenerationModel identifies the GPT native image-generation model family.
func IsGPTImageGenerationModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "gpt-image-")
}

func isGrokImageGenerationModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return model == "grok-imagine" ||
		model == "grok-imagine-edit" ||
		strings.HasPrefix(model, "grok-imagine-image")
}

// IsChatUnsupportedMediaModel reports models that must not be dispatched on
// /v1/chat/completions or /v1/messages. GPT image models and Grok Imagine
// video models have dedicated media endpoints instead.
func IsChatUnsupportedMediaModel(model string) bool {
	return IsGPTImageGenerationModel(model) || xai.IsGrokImagineVideoModel(model)
}

func validateOpenAIImagesModel(model string) error {
	model = strings.TrimSpace(model)
	if isOpenAIImageGenerationModel(model) {
		return nil
	}
	if model == "" {
		return fmt.Errorf("images endpoint requires an image model")
	}
	return fmt.Errorf("images endpoint requires an image model, got %q", model)
}

// imagesModelMatchesExtraPrefix 判断 model 是否落在配置的额外生图模型前缀里。
// 前缀按不区分大小写匹配，条目既可以是厂商前缀（gemini-nano-），也可以是完整模型名。
func imagesModelMatchesExtraPrefix(model string, extraPrefixes []string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	for _, prefix := range extraPrefixes {
		p := strings.ToLower(strings.TrimSpace(prefix))
		if p == "" {
			continue
		}
		if strings.HasPrefix(m, p) {
			return true
		}
	}
	return false
}

// validateCompatibleImagesModelWithExtras 在内置白名单之外再放行
// gateway.openai_images_extra_model_prefixes 里配置的模型名前缀。
// 未配置时与 validateOpenAIImagesModel 完全等价。
func validateCompatibleImagesModelWithExtras(model string, extraPrefixes []string) error {
	if imagesModelMatchesExtraPrefix(model, extraPrefixes) {
		return nil
	}
	return validateOpenAIImagesModel(model)
}

// imagesExtraModelPrefixes 读取配置的额外生图模型前缀；svc/cfg 为空时返回 nil，
// 便于测试里直接构造 &OpenAIGatewayService{}。
func (s *OpenAIGatewayService) imagesExtraModelPrefixes() []string {
	if s == nil || s.cfg == nil {
		return nil
	}
	return s.cfg.Gateway.OpenAIImagesExtraModelPrefixes
}

// isProviderImageModel 判断该模型名是否属于「按原样转发给上游」的厂商生图模型：
// 配置的额外前缀只允许 api_key 账号承接。
func (req *OpenAIImagesRequest) isProviderImageModel(model string) bool {
	if req == nil {
		return false
	}
	return imagesModelMatchesExtraPrefix(model, req.extraModelPrefixes)
}

// RequiredCapabilityForModel also applies the API-key-only fence when channel
// mapping introduces a compatible provider model after request parsing.
func (req *OpenAIImagesRequest) RequiredCapabilityForModel(model string) OpenAIImagesCapability {
	if req.isProviderImageModel(model) {
		return OpenAIImagesCapabilityAPIKey
	}
	if req == nil {
		return OpenAIImagesCapabilityNative
	}
	return req.RequiredCapability
}

func normalizeOpenAIImagesEndpointPath(path string) string {
	trimmed := strings.TrimSpace(path)
	switch {
	case strings.Contains(trimmed, "/images/generations"):
		return openAIImagesGenerationsEndpoint
	case strings.Contains(trimmed, "/images/edits"):
		return openAIImagesEditsEndpoint
	default:
		return ""
	}
}

func classifyOpenAIImagesCapability(req *OpenAIImagesRequest) OpenAIImagesCapability {
	if req == nil {
		return OpenAIImagesCapabilityNative
	}
	if imagesModelMatchesExtraPrefix(req.Model, req.extraModelPrefixes) {
		return OpenAIImagesCapabilityAPIKey
	}
	if req.ExplicitModel || req.ExplicitSize {
		return OpenAIImagesCapabilityNative
	}
	model := strings.ToLower(strings.TrimSpace(req.Model))
	if !strings.HasPrefix(model, "gpt-image-") {
		return OpenAIImagesCapabilityNative
	}
	if req.Stream || req.N != 1 || req.HasMask || req.HasNativeOptions {
		return OpenAIImagesCapabilityNative
	}
	if req.IsEdits() && !req.Multipart {
		return OpenAIImagesCapabilityNative
	}
	if req.ResponseFormat != "" && req.ResponseFormat != "b64_json" {
		return OpenAIImagesCapabilityNative
	}
	return OpenAIImagesCapabilityBasic
}

func hasOpenAINativeImageOptions(exists func(path string) bool) bool {
	for _, path := range []string{
		"background",
		"quality",
		"complexity",
		"style",
		"output_format",
		"output_compression",
		"moderation",
		"input_fidelity",
		"partial_images",
		"frame_count",
		"frame_duration_ms",
	} {
		if exists(path) {
			return true
		}
	}
	return false
}

func isOpenAINativeImageOption(name string) bool {
	switch strings.TrimSpace(strings.ToLower(name)) {
	case "background", "quality", "complexity", "style", "output_format", "output_compression", "moderation", "input_fidelity", "partial_images", "frame_count", "frame_duration_ms":
		return true
	default:
		return false
	}
}

func normalizeOpenAIImageSizeTier(size string) string {
	return NormalizeImageBillingTierOrDefault(size)
}

func (s *OpenAIGatewayService) ForwardImages(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	if parsed == nil {
		return nil, fmt.Errorf("parsed images request is required")
	}
	switch account.Type {
	case AccountTypeAPIKey:
		return s.forwardOpenAIImagesAPIKey(ctx, c, account, body, parsed, channelMappedModel)
	case AccountTypeOAuth, AccountTypeSetupToken:
		return s.forwardOpenAIImagesOAuth(ctx, c, account, parsed, channelMappedModel)
	default:
		return nil, fmt.Errorf("unsupported account type: %s", account.Type)
	}
}

func (s *OpenAIGatewayService) forwardOpenAIImagesAPIKey(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	parsed *OpenAIImagesRequest,
	channelMappedModel string,
) (*OpenAIForwardResult, error) {
	startTime := time.Now()
	requestModel := strings.TrimSpace(parsed.Model)
	if mapped := strings.TrimSpace(channelMappedModel); mapped != "" {
		requestModel = mapped
	}
	if err := validateCompatibleImagesModelWithExtras(requestModel, parsed.extraModelPrefixes); err != nil {
		return nil, err
	}
	upstreamModel := account.GetMappedModel(requestModel)
	if err := validateCompatibleImagesModelWithExtras(upstreamModel, parsed.extraModelPrefixes); err != nil {
		return nil, err
	}
	SetOpsUpstreamModel(c, upstreamModel)
	logger.LegacyPrintf(
		"service.openai_gateway",
		"[OpenAI] Images request routing request_model=%s upstream_model=%s endpoint=%s account_type=%s",
		strings.TrimSpace(parsed.Model),
		upstreamModel,
		parsed.Endpoint,
		account.Type,
	)
	// 中转站把 16 帧 GIF 拼成 4x4 工作表，单边 = ceil(sqrt(frame_count)) × 单帧
	// 最长边；超过 3840 的请求上游只会返回错误（可能还是 HTTP 200 文本）。在发往
	// 上游前直接 400，并给出可用的尺寸/帧数组合，不静默改小 size、不截断帧数。
	// 仅对非官方 base_url 的 API Key 账号生效：这是已知的中转拼图行为，官方
	// OpenAI 与 OAuth 路径是否同样受限未验证，保持原样。
	if sheetErr := validateOpenAIImagesGIFSheetLimit(parsed, account); sheetErr != nil {
		upErr := &OpenAIImagesUpstreamError{
			StatusCode: http.StatusBadRequest,
			ErrorType:  "invalid_request_error",
			Code:       "image_gif_sheet_size_unsupported",
			Param:      "size",
			Message:    sanitizeUpstreamErrorMessage(sheetErr.Error()),
		}
		logger.LegacyPrintf(
			"service.openai_gateway",
			"[OpenAI] Images GIF sheet limit rejected account=%d account_type=%s endpoint=%s frame_count=%d size=%s message=%s",
			account.ID,
			account.Type,
			parsed.Endpoint,
			*parsed.FrameCount,
			strings.TrimSpace(parsed.Size),
			truncateForLog([]byte(upErr.Message), 1024),
		)
		writeOpenAIImagesUpstreamErrorResponse(c, upErr)
		return nil, upErr
	}
	forwardBody, forwardContentType := body, parsed.ContentType
	if !parsed.ExplicitModel || strings.TrimSpace(parsed.Model) != strings.TrimSpace(upstreamModel) {
		var rewriteErr error
		forwardBody, forwardContentType, rewriteErr = rewriteOpenAIImagesModel(body, parsed.ContentType, upstreamModel)
		if rewriteErr != nil {
			return nil, rewriteErr
		}
	}
	forwardBody, err := normalizeOpenAIImagesAnimationFields(forwardBody, forwardContentType)
	if err != nil {
		return nil, err
	}
	upstreamEndpoint := parsed.Endpoint
	officialOpenAI := isOfficialOpenAIImagesBaseURL(account.GetOpenAIBaseURL())
	switch {
	case parsed.IsEdits():
		if officialOpenAI && parsed.Multipart && len(parsed.InputImageURLs) > 0 {
			upErr := newOfficialOpenAIMultipartURLImagesError()
			writeOpenAIImagesUpstreamErrorResponse(c, upErr)
			return nil, upErr
		}
		forwardBody, err = normalizeOpenAIImagesAPIKeyJSONImageRefs(forwardBody, parsed)
		if err != nil {
			return nil, err
		}
	case parsed.Endpoint == openAIImagesGenerationsEndpoint && parsed.HasInputImages() && officialOpenAI:
		if parsed.Multipart && len(parsed.InputImageURLs) > 0 {
			upErr := newOfficialOpenAIMultipartURLImagesError()
			writeOpenAIImagesUpstreamErrorResponse(c, upErr)
			return nil, upErr
		}
		forwardBody, err = normalizeOpenAIImagesAPIKeyJSONImageRefs(forwardBody, parsed)
		if err != nil {
			return nil, err
		}
		upstreamEndpoint = openAIImagesEditsEndpoint
	}
	// 上游请求与客户端脱钩（取 token、建请求、账号侧副作用、计费都要在客户端走后继续），
	// 但「等响应头」和「读响应体」仍跟着客户端：客户端一走就立刻关上游（老板 2026-11-06
	// 的决定，流式与非流式一样，没有继续排空的窗口）。图片只记账上游已上报的用量和已
	// 完成的图片张数，不估算、不编造。此前 #5411 为避免「上游已出图计费、网关记 502 不扣费」
	// 让非流式生图完全脱钩，这个取舍被该决定取代，见 openai_client_gone.go。
	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	defer releaseUpstreamCtx()
	clientCtx := openAIClientContext(ctx, c)

	token, _, err := s.GetAccessToken(upstreamCtx, account)
	if err != nil {
		return nil, err
	}
	upstreamReq, err := s.buildOpenAIImagesRequest(upstreamCtx, c, account, forwardBody, forwardContentType, token, upstreamEndpoint)
	if err != nil {
		return nil, err
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	upstreamStart := time.Now()
	resp, err := s.doOpenAIUpstreamWithHeaderCancel(clientCtx, upstreamReq, proxyURL, account)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if err != nil {
		if clientErr := clientCtx.Err(); clientErr != nil {
			// The client left while the upstream was still generating. Images are billed
			// per image or per image token, so nothing is estimated here: nothing was
			// reported and nothing completed, hence nothing is billed and nothing fails over.
			return nil, clientErr
		}
		return nil, s.handleOpenAIUpstreamTransportError(upstreamCtx, c, account, err, false)
	}
	if resp.StatusCode >= 400 {
		respBody := s.readUpstreamErrorBody(resp)
		_ = resp.Body.Close()
		respBody = s.redactAgentIdentitySensitiveBody(upstreamCtx, account, respBody)
		resp.Body = io.NopCloser(bytes.NewReader(respBody))
		upstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg = sanitizeUpstreamErrorMessage(upstreamMsg)
		if s.shouldFailoverOpenAIUpstreamResponse(account, resp.StatusCode, upstreamMsg, respBody) {
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  resp.Header.Get("x-request-id"),
				UpstreamURL:        safeUpstreamURL(upstreamReq.URL.String()),
				Kind:               "failover",
				Message:            upstreamMsg,
			})
			shouldDisable := s.handleFailoverSideEffects(upstreamCtx, resp, account, respBody, upstreamModel)
			retryableOnSameAccount := !shouldDisable && PoolModeSameAccountRetry(account, resp.StatusCode, resp.Header, respBody)
			if account.IsOpenAIOAuthLike() && resp.StatusCode == http.StatusTooManyRequests {
				return nil, s.newOpenAIAccountFailoverError(account, resp.StatusCode, resp.Header, respBody, upstreamMsg, shouldDisable, retryableOnSameAccount)
			}
			if isOpenAIHTTPUpstreamAccessStateError(resp.StatusCode, upstreamMsg, respBody) {
				return nil, newOpenAIUpstreamFailoverError(resp.StatusCode, resp.Header, respBody, upstreamMsg, retryableOnSameAccount)
			}
			return nil, &UpstreamFailoverError{StatusCode: resp.StatusCode, ResponseBody: respBody, RetryableOnSameAccount: retryableOnSameAccount}
		}
		return s.handleOpenAIImagesErrorResponse(upstreamCtx, resp, c, account, upstreamModel)
	}
	// A client that leaves while the answer is still arriving closes the upstream at
	// once, stream or not.
	resp.Body = s.openAIBufferedBodyWithCancel(clientCtx, resp.Body)
	defer func() { _ = resp.Body.Close() }()

	var usage OpenAIUsage
	imageCount := parsed.N
	var firstTokenMs *int
	if parsed.Stream && isEventStreamResponse(resp.Header) {
		translateEditToGeneration := parsed.Endpoint == openAIImagesGenerationsEndpoint && upstreamEndpoint == openAIImagesEditsEndpoint
		streamUsage, streamCount, streamSizes, ttft, err := s.handleOpenAIImagesStreamingResponseWithOptions(resp, c, startTime, nil, translateEditToGeneration)
		if err != nil {
			if streamCount > 0 {
				return &OpenAIForwardResult{
					RequestID:        resp.Header.Get("x-request-id"),
					UpstreamHeaders:  resp.Header,
					Usage:            streamUsage,
					Model:            requestModel,
					UpstreamModel:    upstreamModel,
					Stream:           parsed.Stream,
					ResponseHeaders:  resp.Header.Clone(),
					Duration:         time.Since(startTime),
					FirstTokenMs:     ttft,
					ImageCount:       streamCount,
					ImageSize:        parsed.SizeTier,
					ImageInputSize:   parsed.Size,
					ImageOutputSizes: streamSizes,
				}, err
			}
			return nil, err
		}
		usage = streamUsage
		imageCount = streamCount
		imageOutputSizes := streamSizes
		firstTokenMs = ttft
		return &OpenAIForwardResult{
			RequestID:        resp.Header.Get("x-request-id"),
			UpstreamHeaders:  resp.Header,
			Usage:            usage,
			Model:            requestModel,
			UpstreamModel:    upstreamModel,
			Stream:           parsed.Stream,
			ResponseHeaders:  resp.Header.Clone(),
			Duration:         time.Since(startTime),
			FirstTokenMs:     firstTokenMs,
			ImageCount:       imageCount,
			ImageSize:        parsed.SizeTier,
			ImageInputSize:   parsed.Size,
			ImageOutputSizes: imageOutputSizes,
		}, nil
	} else {
		nonStreamUsage, nonStreamCount, nonStreamSizes, err := s.handleOpenAIImagesNonStreamingResponse(upstreamCtx, resp, c, account, parsed)
		if err != nil {
			return nil, err
		}
		usage = nonStreamUsage
		if nonStreamCount > 0 {
			imageCount = nonStreamCount
		}
		return &OpenAIForwardResult{
			RequestID:        resp.Header.Get("x-request-id"),
			UpstreamHeaders:  resp.Header,
			Usage:            usage,
			Model:            requestModel,
			UpstreamModel:    upstreamModel,
			Stream:           parsed.Stream,
			ResponseHeaders:  resp.Header.Clone(),
			Duration:         time.Since(startTime),
			FirstTokenMs:     firstTokenMs,
			ImageCount:       imageCount,
			ImageSize:        parsed.SizeTier,
			ImageInputSize:   parsed.Size,
			ImageOutputSizes: nonStreamSizes,
		}, nil
	}
}

func (s *OpenAIGatewayService) buildOpenAIImagesRequest(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	body []byte,
	contentType string,
	token string,
	endpoint string,
) (*http.Request, error) {
	targetURL := openAIImagesGenerationsURL
	if endpoint == openAIImagesEditsEndpoint {
		targetURL = openAIImagesEditsURL
	}
	baseURL := account.GetOpenAIBaseURL()
	if baseURL != "" {
		validatedURL, err := s.validateUpstreamBaseURL(baseURL)
		if err != nil {
			return nil, err
		}
		targetURL = buildOpenAIImagesURL(validatedURL, endpoint)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req = req.WithContext(WithHTTPUpstreamProfile(req.Context(), HTTPUpstreamProfileOpenAIImages))
	authHeaders, err := s.buildOpenAIAuthenticationHeaders(ctx, account, token)
	if err != nil {
		return nil, fmt.Errorf("build openai authentication headers: %w", err)
	}
	for key, values := range authHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	for key, values := range c.Request.Header {
		if !openaiPassthroughAllowedHeaders[strings.ToLower(key)] {
			continue
		}
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	customUA := account.GetOpenAIUserAgent()
	if customUA != "" {
		req.Header.Set("User-Agent", customUA)
	}
	if strings.TrimSpace(contentType) != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// 账号级请求头覆写（仅 openai api_key 账号启用时生效；OAuth 路径 no-op）
	account.ApplyHeaderOverrides(req.Context(), req.Header)
	return req, nil
}

func buildOpenAIImagesURL(base string, endpoint string) string {
	return buildOpenAIEndpointURL(base, endpoint)
}

func rewriteOpenAIImagesModel(body []byte, contentType string, model string) ([]byte, string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return body, contentType, nil
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err == nil && strings.EqualFold(mediaType, "multipart/form-data") {
		rewrittenBody, rewrittenType, rewriteErr := rewriteOpenAIImagesMultipartModel(body, contentType, model)
		return rewrittenBody, rewrittenType, rewriteErr
	}
	rewritten, err := sjson.SetBytes(body, "model", model)
	if err != nil {
		return nil, "", fmt.Errorf("rewrite image request model: %w", err)
	}
	return rewritten, contentType, nil
}

func rewriteOpenAIImagesMultipartModel(body []byte, contentType string, model string) ([]byte, string, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, "", fmt.Errorf("parse multipart content-type: %w", err)
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return nil, "", fmt.Errorf("multipart boundary is required")
	}

	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	modelWritten := false

	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("read multipart body: %w", err)
		}

		formName := strings.TrimSpace(part.FormName())
		partHeader := cloneMultipartHeader(part.Header)
		target, err := writer.CreatePart(partHeader)
		if err != nil {
			_ = part.Close()
			return nil, "", fmt.Errorf("create multipart part: %w", err)
		}

		if formName == "model" && part.FileName() == "" {
			if _, err := target.Write([]byte(model)); err != nil {
				_ = part.Close()
				return nil, "", fmt.Errorf("rewrite multipart model: %w", err)
			}
			modelWritten = true
			_ = part.Close()
			continue
		}
		if _, err := io.Copy(target, part); err != nil {
			_ = part.Close()
			return nil, "", fmt.Errorf("copy multipart part: %w", err)
		}
		_ = part.Close()
	}

	if !modelWritten {
		if err := writer.WriteField("model", model); err != nil {
			return nil, "", fmt.Errorf("append multipart model field: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("finalize multipart body: %w", err)
	}
	return buffer.Bytes(), writer.FormDataContentType(), nil
}

func cloneMultipartHeader(src textproto.MIMEHeader) textproto.MIMEHeader {
	dst := make(textproto.MIMEHeader, len(src))
	for key, values := range src {
		copied := make([]string, len(values))
		copy(copied, values)
		dst[key] = copied
	}
	return dst
}

func (s *OpenAIGatewayService) handleOpenAIImagesNonStreamingResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	parsed *OpenAIImagesRequest,
) (OpenAIUsage, int, []string, error) {
	body, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return OpenAIUsage{}, 0, nil, err
	}
	body = s.backfillOpenAIImagesB64JSON(ctx, account, parsed, body)
	// A relay or a normalizing upstream may ignore explicit GIF animation
	// controls; repair the returned animation before it reaches the client.
	body = normalizeOpenAIImagesGIFAnimationResponseBody(body, parsed)
	if upstreamFinancialFailureEnvelope(body) {
		WriteUpstreamFinancialError(c, 0, body)
		usage, _ := extractOpenAIUsageFromJSONBytes(body)
		return usage, 0, nil, fmt.Errorf("images upstream financial error")
	}
	// A relay can answer a rejected image request with HTTP 200 and a plain-text
	// error body. Treating that as success both misleads clients that only check
	// the status code and bills an image that was never generated. Only
	// recognizable image error shapes are reclassified (see
	// openAIImagesHTTP200Error); a normal data[].b64_json/url payload is
	// untouched.
	if upstreamErr := openAIImagesHTTP200Error(body, resp.Header); upstreamErr != nil {
		setOpsUpstreamError(c, upstreamErr.clientStatusCode(), upstreamErr.clientMessage(), "")
		if account != nil {
			logger.LegacyPrintf(
				"service.openai_gateway",
				"[OpenAI] Images upstream returned HTTP 200 with an error payload account=%d upstream_request_id=%s error_code=%s message=%s",
				account.ID,
				upstreamErr.UpstreamRequestID,
				upstreamErr.Code,
				truncateForLog([]byte(upstreamErr.Message), 1024),
			)
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				ProxyID:            opsUpstreamProxyID(account),
				ProxyName:          opsUpstreamProxyName(account),
				Platform:           account.Platform,
				AccountID:          account.ID,
				AccountName:        account.Name,
				UpstreamStatusCode: resp.StatusCode,
				UpstreamRequestID:  upstreamErr.UpstreamRequestID,
				Kind:               "response_error",
				Message:            upstreamErr.clientMessage(),
			})
		}
		writeOpenAIImagesUpstreamErrorResponse(c, upstreamErr)
		return OpenAIUsage{}, 0, nil, upstreamErr
	}
	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	contentType := "application/json"
	if s.cfg != nil && !s.cfg.Security.ResponseHeaders.Enabled {
		if upstreamType := resp.Header.Get("Content-Type"); upstreamType != "" {
			contentType = upstreamType
		}
	}
	c.Data(resp.StatusCode, contentType, body)

	usage, _ := extractOpenAIUsageFromJSONBytes(body)
	return usage, extractOpenAIImageCountFromJSONBytes(body), collectOpenAIResponseImageOutputSizesFromJSONBytes(body), nil
}

func writeOpenAIImagesMultilineSSEEvent(c *gin.Context, flusher http.Flusher, eventName string, payload []byte) error {
	if strings.TrimSpace(eventName) != "" {
		if _, err := fmt.Fprintf(c.Writer, "event: %s\n", eventName); err != nil {
			return err
		}
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(string(payload), "\r\n", "\n"), "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if _, err := fmt.Fprintf(c.Writer, "data: %s\n", line); err != nil {
			return err
		}
	}
	if _, err := c.Writer.Write([]byte("\n")); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func (s *OpenAIGatewayService) handleOpenAIImagesStreamingResponse(
	resp *http.Response,
	c *gin.Context,
	startTime time.Time,
	directRequests ...*OpenAIImagesRequest,
) (OpenAIUsage, int, []string, *int, error) {
	var direct *OpenAIImagesRequest
	if len(directRequests) > 0 {
		direct = directRequests[0]
	}
	return s.handleOpenAIImagesStreamingResponseWithOptions(resp, c, startTime, direct, false)
}

func (s *OpenAIGatewayService) handleOpenAIImagesStreamingResponseWithOptions(
	resp *http.Response,
	c *gin.Context,
	startTime time.Time,
	direct *OpenAIImagesRequest,
	translateEditToGenerationEvents bool,
) (OpenAIUsage, int, []string, *int, error) {
	rawPassthrough := direct == nil && !translateEditToGenerationEvents
	responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "text/event-stream"
	}
	c.Status(resp.StatusCode)
	c.Header("Content-Type", contentType)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return OpenAIUsage{}, 0, nil, nil, fmt.Errorf("streaming is not supported by response writer")
	}

	usage := OpenAIUsage{}
	imageCounter := newOpenAIImageOutputCounter()
	var firstTokenMs *int
	clientDisconnected := false
	lastDownstreamWriteAt := time.Now()
	var fallbackBody bytes.Buffer
	fallbackBytes := int64(0)
	fallbackLimit := resolveUpstreamResponseReadLimit(s.cfg)
	seenSSEData := false
	fallbackTooLarge := false
	var sseData openAISSEDataAccumulator
	currentEventName := ""
	pendingErrorHeader := ""
	financialTerminal := false
	var streamErr error
	// markClientDisconnected is the single exit for a departed client whose context
	// did not end first: a failed write to it. The upstream is closed at once so it
	// stops producing output nobody reads; frames already buffered are still
	// processed, so an image the upstream had completed is still counted.
	markClientDisconnected := func() {
		if clientDisconnected {
			return
		}
		clientDisconnected = true
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images stream client disconnected, upstream connection closed")
	}
	finish := func() error {
		if direct == nil {
			return nil
		}
		if streamErr != nil {
			return streamErr
		}
		if !seenSSEData || imageCounter.Count() < max(direct.N, 1) {
			return newOpenAIUpstreamStreamReadError(ErrOpenAIUpstreamStreamTruncated)
		}
		return nil
	}

	processSSEData := func(dataBytes []byte) {
		seenSSEData = true
		fallbackBody.Reset()
		fallbackBytes = 0
		if direct != nil && strings.HasSuffix(gjson.GetBytes(dataBytes, "type").String(), ".completed") {
			// Repair a GIF animation the native endpoint normalized away from the
			// requested frame_count/frame_duration_ms/size before the client sees
			// it and before size metadata is derived from the bytes.
			dataBytes = normalizeOpenAIImagesGIFAnimationEvent(dataBytes, direct)
			if size := detectOpenAIImageResultSize(gjson.GetBytes(dataBytes, "b64_json").String()); size != "" {
				dataBytes, _ = sjson.SetBytes(dataBytes, "size", size)
			}
		}
		mergeOpenAIUsage(&usage, dataBytes)
		imageCounter.AddSSEData(dataBytes)
		if direct == nil {
			if !translateEditToGenerationEvents {
				return
			}
			if string(dataBytes) == "[DONE]" {
				if !clientDisconnected {
					if _, writeErr := c.Writer.Write([]byte("data: [DONE]\n\n")); writeErr != nil {
						markClientDisconnected()
					} else {
						flusher.Flush()
						lastDownstreamWriteAt = time.Now()
					}
				}
				return
			}
			eventType := ""
			if gjson.ValidBytes(dataBytes) {
				jsonType := strings.TrimSpace(gjson.GetBytes(dataBytes, "type").String())
				if strings.HasPrefix(jsonType, "image_edit.") {
					jsonType = strings.Replace(jsonType, "image_edit.", "image_generation.", 1)
					dataBytes, _ = sjson.SetBytes(dataBytes, "type", jsonType)
				}
				var compacted bytes.Buffer
				if json.Compact(&compacted, dataBytes) == nil {
					dataBytes = compacted.Bytes()
				}
				eventType = jsonType
			}
			if eventType == "" && currentEventName != "" {
				eventType = currentEventName
				if strings.HasPrefix(eventType, "image_edit.") {
					eventType = strings.Replace(eventType, "image_edit.", "image_generation.", 1)
				}
			}
			if !clientDisconnected {
				if bytes.ContainsAny(dataBytes, "\r\n") {
					if err := writeOpenAIImagesMultilineSSEEvent(c, flusher, eventType, dataBytes); err != nil {
						markClientDisconnected()
					} else {
						lastDownstreamWriteAt = time.Now()
					}
				} else if err := s.writeOpenAIImagesStreamEvent(c, flusher, eventType, dataBytes); err != nil {
					markClientDisconnected()
				} else {
					lastDownstreamWriteAt = time.Now()
				}
			}
			return
		}
		if string(dataBytes) == "[DONE]" {
			return
		}
		if directUsage, ok := codexDirectImagesUsage(dataBytes); ok {
			mergeOpenAIUsageNonZero(&usage, directUsage)
		}
		if observer := upstreamResponseModelObserverFromContext(c); observer != nil {
			observer.Observe(gjson.GetBytes(dataBytes, "model").String(), strings.HasSuffix(gjson.GetBytes(dataBytes, "type").String(), ".completed"))
		}
		if upstreamErr := openAIImagesUpstreamErrorFromSSEPayload(dataBytes); upstreamErr != nil {
			streamErr = upstreamErr
		}
		if !gjson.ValidBytes(dataBytes) {
			streamErr = newOpenAIUpstreamStreamReadError(fmt.Errorf("invalid image stream JSON"))
			return
		}
		eventType := gjson.GetBytes(dataBytes, "type").String()
		// The native edit endpoint still names its events image_generation.*;
		// keep the edit event names clients already use, and vice versa when a
		// generations request with reference images was routed to /images/edits.
		if strings.HasPrefix(eventType, "image_generation.") && direct.IsEdits() {
			eventType = strings.Replace(eventType, "image_generation.", "image_edit.", 1)
			dataBytes, _ = sjson.SetBytes(dataBytes, "type", eventType)
		} else if strings.HasPrefix(eventType, "image_edit.") && !direct.IsEdits() {
			eventType = strings.Replace(eventType, "image_edit.", "image_generation.", 1)
			dataBytes, _ = sjson.SetBytes(dataBytes, "type", eventType)
		}
		if direct.ResponseFormat == "url" {
			b64 := gjson.GetBytes(dataBytes, "b64_json").String()
			format := gjson.GetBytes(dataBytes, "output_format").String()
			if format == "" {
				format = direct.OutputFormat
			}
			dataBytes = codexDirectImageURL(dataBytes, "", format)
			// The existing streaming contract keeps b64_json alongside url.
			if b64 != "" {
				dataBytes, _ = sjson.SetBytes(dataBytes, "b64_json", b64)
			}
		}
		if !clientDisconnected {
			if err := s.writeOpenAIImagesStreamEvent(c, flusher, eventType, dataBytes); err != nil {
				markClientDisconnected()
			} else {
				lastDownstreamWriteAt = time.Now()
			}
		}
	}

	flushSSEEvent := func() {
		sseData.Flush(processSSEData)
		currentEventName = ""
	}

	processLine := func(line []byte) {
		if financialTerminal {
			return
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "event: error" {
			pendingErrorHeader = string(line)
			return
		}
		if data, ok := extractOpenAISSEDataLine(strings.TrimRight(string(line), "\r\n")); ok {
			if (pendingErrorHeader != "" || upstreamFinancialFailureEnvelope([]byte(data))) && WriteUpstreamFinancialError(c, 0, []byte(data)) {
				financialTerminal = true
				return
			}
		}
		if pendingErrorHeader != "" {
			if rawPassthrough {
				line = append([]byte(pendingErrorHeader), line...)
			} else {
				currentEventName = "error"
			}
			pendingErrorHeader = ""
		}
		if len(line) == 0 {
			return
		}
		if firstTokenMs == nil {
			ms := int(time.Since(startTime).Milliseconds())
			firstTokenMs = &ms
		}
		if !clientDisconnected && rawPassthrough {
			if _, writeErr := c.Writer.Write(line); writeErr != nil {
				markClientDisconnected()
			} else {
				flusher.Flush()
				lastDownstreamWriteAt = time.Now()
			}
		}

		trimmedLine := strings.TrimRight(string(line), "\r\n")
		if translateEditToGenerationEvents && direct == nil {
			if strings.HasPrefix(trimmedLine, ":") {
				if !clientDisconnected {
					if _, writeErr := c.Writer.Write(line); writeErr != nil {
						markClientDisconnected()
					} else {
						flusher.Flush()
						lastDownstreamWriteAt = time.Now()
					}
				}
				return
			}
			if strings.HasPrefix(trimmedLine, "event:") {
				currentEventName = strings.TrimSpace(strings.TrimPrefix(trimmedLine, "event:"))
				return
			}
			if data, ok := extractOpenAISSEDataLine(trimmedLine); ok && strings.TrimSpace(data) == "[DONE]" {
				flushSSEEvent()
				seenSSEData = true
				if !clientDisconnected {
					if _, writeErr := c.Writer.Write([]byte("data: [DONE]\n\n")); writeErr != nil {
						markClientDisconnected()
					} else {
						flusher.Flush()
						lastDownstreamWriteAt = time.Now()
					}
				}
				return
			}
		}
		if _, ok := extractOpenAISSEDataLine(trimmedLine); ok || strings.TrimSpace(trimmedLine) == "" {
			sseData.AddLine(trimmedLine, processSSEData)
			if strings.TrimSpace(trimmedLine) == "" {
				currentEventName = ""
			}
			return
		}
		if !seenSSEData && !fallbackTooLarge {
			fallbackBytes += int64(len(line))
			if fallbackBytes <= fallbackLimit {
				_, _ = fallbackBody.Write(line)
			} else {
				fallbackTooLarge = true
				fallbackBody.Reset()
			}
		}
	}

	finalizeFallbackBody := func() {
		if direct != nil {
			return
		}
		if seenSSEData || fallbackBody.Len() == 0 {
			return
		}
		if translateEditToGenerationEvents && !clientDisconnected {
			if _, writeErr := c.Writer.Write(fallbackBody.Bytes()); writeErr != nil {
				markClientDisconnected()
			} else {
				flusher.Flush()
				lastDownstreamWriteAt = time.Now()
			}
		}
		body := bytes.TrimSpace(fallbackBody.Bytes())
		if len(body) == 0 {
			return
		}
		mergeOpenAIUsage(&usage, body)
		imageCounter.AddJSONResponse(body)
	}

	streamLineLimit := int(fallbackLimit)
	if streamLineLimit < openAIImagesSSELineMaxBytes {
		streamLineLimit = openAIImagesSSELineMaxBytes
	}
	streamFrameLimit := int64(streamLineLimit)
	streamInterval := s.openAIImageStreamDataInterval()
	keepaliveInterval := s.openAIImageStreamKeepaliveInterval()
	if streamInterval <= 0 && keepaliveInterval <= 0 {
		reader := bufio.NewReader(newUpstreamErrorFrameReader(resp.Body, streamFrameLimit))
		for {
			line, err := readSSELineLimited(reader, streamLineLimit)
			processLine(line)
			if financialTerminal {
				return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, fmt.Errorf("images upstream financial error")
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				flushSSEEvent()
				return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, err
			}
		}
		flushSSEEvent()
		finalizeFallbackBody()
		return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, finish()
	}

	type readEvent struct {
		line []byte
		err  error
	}
	events := make(chan readEvent, 16)
	done := make(chan struct{})
	sendEvent := func(ev readEvent) bool {
		select {
		case events <- ev:
			return true
		case <-done:
			return false
		}
	}
	var lastReadAt int64
	atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
	go func() {
		defer close(events)
		reader := bufio.NewReader(newUpstreamErrorFrameReader(&sseActivityReader{r: resp.Body, lastReadAt: &lastReadAt}, streamFrameLimit))
		for {
			line, err := readSSELineLimited(reader, streamLineLimit)
			if len(line) > 0 {
				atomic.StoreInt64(&lastReadAt, time.Now().UnixNano())
			}
			if len(line) > 0 && !sendEvent(readEvent{line: line}) {
				return
			}
			if err == io.EOF {
				return
			}
			if err != nil {
				_ = sendEvent(readEvent{err: err})
				return
			}
		}
	}()
	defer close(done)

	var intervalTicker *time.Ticker
	if streamInterval > 0 {
		intervalTicker = time.NewTicker(streamInterval)
		defer intervalTicker.Stop()
	}
	var intervalCh <-chan time.Time
	if intervalTicker != nil {
		intervalCh = intervalTicker.C
	}

	var keepaliveTicker *time.Ticker
	if keepaliveInterval > 0 {
		keepaliveTicker = time.NewTicker(keepaliveInterval)
		defer keepaliveTicker.Stop()
	}
	var keepaliveCh <-chan time.Time
	if keepaliveTicker != nil {
		keepaliveCh = keepaliveTicker.C
	}

	for {
		select {
		case ev, ok := <-events:
			if !ok {
				flushSSEEvent()
				finalizeFallbackBody()
				return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, finish()
			}
			if ev.err != nil {
				flushSSEEvent()
				return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, ev.err
			}
			processLine(ev.line)
			if financialTerminal {
				return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, fmt.Errorf("images upstream financial error")
			}
		case <-intervalCh:
			lastRead := time.Unix(0, atomic.LoadInt64(&lastReadAt))
			if time.Since(lastRead) < streamInterval {
				continue
			}
			if clientDisconnected {
				return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, fmt.Errorf("image stream incomplete after timeout")
			}
			logger.LegacyPrintf("service.openai_gateway", "[OpenAI] Images stream data interval timeout: interval=%s", streamInterval)
			_ = s.writeOpenAIImagesStreamEvent(c, flusher, "error", buildOpenAIImagesStreamErrorBody(fmt.Sprintf("upstream image stream idle for %s", streamInterval)))
			return usage, imageCounter.Count(), imageCounter.Sizes(), firstTokenMs, fmt.Errorf("image stream data interval timeout")
		case <-keepaliveCh:
			if clientDisconnected || time.Since(lastDownstreamWriteAt) < keepaliveInterval {
				continue
			}
			if _, writeErr := io.WriteString(c.Writer, ":\n\n"); writeErr != nil {
				markClientDisconnected()
				continue
			}
			flusher.Flush()
			lastDownstreamWriteAt = time.Now()
		}
	}
}

func (s *OpenAIGatewayService) openAIImageStreamDataInterval() time.Duration {
	if s == nil || s.cfg == nil || s.cfg.Gateway.ImageStreamDataIntervalTimeout <= 0 {
		return 0
	}
	return time.Duration(s.cfg.Gateway.ImageStreamDataIntervalTimeout) * time.Second
}

func (s *OpenAIGatewayService) openAIImageStreamKeepaliveInterval() time.Duration {
	if s == nil || s.cfg == nil || s.cfg.Gateway.ImageStreamKeepaliveInterval <= 0 {
		return 0
	}
	return time.Duration(s.cfg.Gateway.ImageStreamKeepaliveInterval) * time.Second
}

func extractOpenAIImagesBillableCountFromJSONBytes(body []byte) int {
	if count := extractOpenAIImageCountFromJSONBytes(body); count > 0 {
		return count
	}
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return 0
	}
	if count := int(gjson.GetBytes(body, "usage.images").Int()); count > 0 {
		return count
	}
	if count := int(gjson.GetBytes(body, "tool_usage.image_gen.images").Int()); count > 0 {
		return count
	}
	eventType := strings.TrimSpace(gjson.GetBytes(body, "type").String())
	if eventType == "" || !strings.HasSuffix(eventType, ".completed") {
		return 0
	}
	if gjson.GetBytes(body, "b64_json").Exists() || gjson.GetBytes(body, "url").Exists() {
		return 1
	}
	return 0
}

func mergeOpenAIUsage(dst *OpenAIUsage, body []byte) {
	if dst == nil {
		return
	}
	if parsed, ok := extractOpenAIUsageFromJSONBytes(body); ok {
		if parsed.InputTokens > 0 {
			dst.InputTokens = parsed.InputTokens
		}
		if parsed.OutputTokens > 0 {
			dst.OutputTokens = parsed.OutputTokens
		}
		if parsed.CacheReadInputTokens > 0 {
			dst.CacheReadInputTokens = parsed.CacheReadInputTokens
		}
		if parsed.ImageInputTokens > 0 {
			dst.ImageInputTokens = parsed.ImageInputTokens
		}
		if parsed.ImageOutputTokens > 0 {
			dst.ImageOutputTokens = parsed.ImageOutputTokens
		}
	}
}

func extractOpenAIImageCountFromJSONBytes(body []byte) int {
	return countOpenAIResponseImageOutputsFromJSONBytes(body)
}

type openAIImagePointerInfo struct {
	Pointer     string
	DownloadURL string
	B64JSON     string
	MimeType    string
	Prompt      string
}

func collectOpenAIImagePointers(body []byte) []openAIImagePointerInfo {
	if len(body) == 0 {
		return nil
	}
	prompt := ""
	for _, path := range []string{
		"message.metadata.dalle.prompt",
		"metadata.dalle.prompt",
		"revised_prompt",
	} {
		if value := strings.TrimSpace(gjson.GetBytes(body, path).String()); value != "" {
			prompt = value
			break
		}
	}
	matches := openAIImagePointerMatches(body)
	out := make([]openAIImagePointerInfo, 0, len(matches))
	for _, pointer := range matches {
		out = append(out, openAIImagePointerInfo{Pointer: pointer, Prompt: prompt})
	}
	return mergeOpenAIImagePointerInfos(out, collectOpenAIImageInlineAssets(body, prompt))
}

func openAIImagePointerMatches(body []byte) []string {
	raw := string(body)
	matches := make([]string, 0, 4)
	for _, prefix := range []string{"file-service://", "sediment://"} {
		start := 0
		for {
			idx := strings.Index(raw[start:], prefix)
			if idx < 0 {
				break
			}
			idx += start
			end := idx + len(prefix)
			for end < len(raw) {
				ch := raw[end]
				if ch != '-' && ch != '_' &&
					(ch < '0' || ch > '9') &&
					(ch < 'a' || ch > 'z') &&
					(ch < 'A' || ch > 'Z') {
					break
				}
				end++
			}
			matches = append(matches, raw[idx:end])
			start = end
		}
	}
	return dedupeStrings(matches)
}

func mergeOpenAIImagePointerInfos(existing []openAIImagePointerInfo, next []openAIImagePointerInfo) []openAIImagePointerInfo {
	if len(next) == 0 {
		return existing
	}
	seen := make(map[string]openAIImagePointerInfo, len(existing)+len(next))
	out := make([]openAIImagePointerInfo, 0, len(existing)+len(next))
	for _, item := range existing {
		if key := item.identityKey(); key != "" {
			seen[key] = item
		}
		out = append(out, item)
	}
	for _, item := range next {
		key := item.identityKey()
		if key == "" {
			continue
		}
		if existingItem, ok := seen[key]; ok {
			merged := mergeOpenAIImagePointerInfo(existingItem, item)
			if merged != existingItem {
				for i := range out {
					if out[i].identityKey() == key {
						out[i] = merged
						break
					}
				}
				seen[key] = merged
			}
			continue
		}
		seen[key] = item
		out = append(out, item)
	}
	return out
}

func (i openAIImagePointerInfo) identityKey() string {
	switch {
	case strings.TrimSpace(i.Pointer) != "":
		return "pointer:" + strings.TrimSpace(i.Pointer)
	case strings.TrimSpace(i.DownloadURL) != "":
		return "download:" + strings.TrimSpace(i.DownloadURL)
	case strings.TrimSpace(i.B64JSON) != "":
		b64 := strings.TrimSpace(i.B64JSON)
		if len(b64) > 64 {
			b64 = b64[:64]
		}
		return "b64:" + b64
	default:
		return ""
	}
}

func mergeOpenAIImagePointerInfo(existing, next openAIImagePointerInfo) openAIImagePointerInfo {
	merged := existing
	if strings.TrimSpace(merged.Pointer) == "" {
		merged.Pointer = next.Pointer
	}
	if strings.TrimSpace(merged.DownloadURL) == "" {
		merged.DownloadURL = next.DownloadURL
	}
	if strings.TrimSpace(merged.B64JSON) == "" {
		merged.B64JSON = next.B64JSON
	}
	if strings.TrimSpace(merged.MimeType) == "" {
		merged.MimeType = next.MimeType
	}
	if strings.TrimSpace(merged.Prompt) == "" {
		merged.Prompt = next.Prompt
	}
	return merged
}

func resolveOpenAIImageBytes(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	conversationID string,
	pointer openAIImagePointerInfo,
	errorBodyReadLimit int64,
) ([]byte, error) {
	if normalized := normalizeOpenAIImageBase64(pointer.B64JSON); normalized != "" {
		return base64.StdEncoding.DecodeString(normalized)
	}
	if downloadURL := strings.TrimSpace(pointer.DownloadURL); downloadURL != "" {
		return downloadOpenAIImageBytes(ctx, client, headers, downloadURL, errorBodyReadLimit)
	}
	if strings.TrimSpace(pointer.Pointer) == "" {
		return nil, fmt.Errorf("image asset is missing pointer, url, and base64 data")
	}
	downloadURL, err := fetchOpenAIImageDownloadURL(ctx, client, headers, conversationID, pointer.Pointer, errorBodyReadLimit)
	if err != nil {
		return nil, err
	}
	return downloadOpenAIImageBytes(ctx, client, headers, downloadURL, errorBodyReadLimit)
}

func normalizeOpenAIImageBase64(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		if idx := strings.Index(raw, ","); idx >= 0 && idx+1 < len(raw) {
			raw = raw[idx+1:]
		}
	}
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, "=") + strings.Repeat("=", (4-len(raw)%4)%4)
	if raw == "" {
		return ""
	}
	if _, err := base64.StdEncoding.DecodeString(raw); err != nil {
		return ""
	}
	return raw
}

func collectOpenAIImageInlineAssets(body []byte, fallbackPrompt string) []openAIImagePointerInfo {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil
	}
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil
	}
	var out []openAIImagePointerInfo
	walkOpenAIImageInlineAssets(decoded, strings.TrimSpace(fallbackPrompt), &out)
	return out
}

func walkOpenAIImageInlineAssets(node any, prompt string, out *[]openAIImagePointerInfo) {
	switch value := node.(type) {
	case map[string]any:
		localPrompt := prompt
		for _, key := range []string{"revised_prompt", "image_gen_title", "prompt"} {
			if v, ok := value[key].(string); ok && strings.TrimSpace(v) != "" {
				localPrompt = strings.TrimSpace(v)
				break
			}
		}
		item := openAIImagePointerInfo{
			Prompt:      localPrompt,
			Pointer:     firstNonEmptyString(value["asset_pointer"], value["pointer"]),
			DownloadURL: firstNonEmptyString(value["download_url"], value["url"], value["image_url"]),
			B64JSON:     firstNonEmptyString(value["b64_json"], value["base64"], value["image_base64"]),
			MimeType:    firstNonEmptyString(value["mime_type"], value["mimeType"], value["content_type"]),
		}
		switch {
		case strings.HasPrefix(strings.TrimSpace(item.Pointer), "file-service://"),
			strings.HasPrefix(strings.TrimSpace(item.Pointer), "sediment://"),
			isLikelyOpenAIImageDownloadURL(item.DownloadURL),
			normalizeOpenAIImageBase64(item.B64JSON) != "":
			*out = append(*out, item)
		}
		for _, child := range value {
			walkOpenAIImageInlineAssets(child, localPrompt, out)
		}
	case []any:
		for _, child := range value {
			walkOpenAIImageInlineAssets(child, prompt, out)
		}
	}
}

func firstNonEmptyString(values ...any) string {
	for _, value := range values {
		if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func isLikelyOpenAIImageDownloadURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(raw), "data:image/") {
		return true
	}
	if !strings.HasPrefix(strings.ToLower(raw), "http://") && !strings.HasPrefix(strings.ToLower(raw), "https://") {
		return false
	}
	lower := strings.ToLower(raw)
	return strings.Contains(lower, "/download") ||
		strings.Contains(lower, ".png") ||
		strings.Contains(lower, ".jpg") ||
		strings.Contains(lower, ".jpeg") ||
		strings.Contains(lower, ".webp")
}

func fetchOpenAIImageDownloadURL(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	conversationID string,
	pointer string,
	errorBodyReadLimit int64,
) (string, error) {
	url := ""
	allowConversationRetry := false
	switch {
	case strings.HasPrefix(pointer, "file-service://"):
		fileID := strings.TrimPrefix(pointer, "file-service://")
		url = fmt.Sprintf("%s/%s/download", openAIChatGPTFilesURL, fileID)
	case strings.HasPrefix(pointer, "sediment://"):
		attachmentID := strings.TrimPrefix(pointer, "sediment://")
		url = fmt.Sprintf("https://chatgpt.com/backend-api/conversation/%s/attachment/%s/download", conversationID, attachmentID)
		allowConversationRetry = true
	default:
		return "", fmt.Errorf("unsupported image pointer: %s", pointer)
	}

	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		var result struct {
			DownloadURL string `json:"download_url"`
		}
		resp, err := client.R().
			SetContext(ctx).
			SetHeaders(headerToMap(headers)).
			SetSuccessResult(&result).
			Get(url)
		if err != nil {
			lastErr = err
		} else if resp.IsSuccessState() && strings.TrimSpace(result.DownloadURL) != "" {
			return strings.TrimSpace(result.DownloadURL), nil
		} else {
			statusErr := newOpenAIImageStatusError(resp, "fetch image download url failed", errorBodyReadLimit)
			if !allowConversationRetry || !isOpenAIImageTransientConversationNotFoundError(statusErr) {
				return "", statusErr
			}
			lastErr = statusErr
		}
		if attempt == 7 {
			break
		}
		timer := time.NewTimer(750 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return "", ctx.Err()
		case <-timer.C:
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("fetch image download url failed")
	}
	return "", lastErr
}

func downloadOpenAIImageBytes(ctx context.Context, client *req.Client, headers http.Header, downloadURL string, errorBodyReadLimit int64) ([]byte, error) {
	request := client.R().
		SetContext(ctx).
		DisableAutoReadResponse()

	if strings.HasPrefix(downloadURL, openAIChatGPTStartURL) {
		downloadHeaders := cloneHTTPHeader(headers)
		downloadHeaders.Set("Accept", "image/*,*/*;q=0.8")
		downloadHeaders.Del("Content-Type")
		request.SetHeaders(headerToMap(downloadHeaders))
	} else {
		userAgent := strings.TrimSpace(headers.Get("User-Agent"))
		if userAgent == "" {
			userAgent = openAIImageBackendUserAgent
		}
		request.SetHeader("User-Agent", userAgent)
	}

	resp, err := request.Get(downloadURL)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newOpenAIImageStatusError(resp, "download image bytes failed", errorBodyReadLimit)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, openAIImageMaxDownloadBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > openAIImageMaxDownloadBytes {
		return nil, fmt.Errorf("downloaded image exceeds %d bytes", openAIImageMaxDownloadBytes)
	}
	return data, nil
}

type openAIImageStatusError struct {
	StatusCode      int
	Message         string
	ResponseBody    []byte
	ResponseHeaders http.Header
	RequestID       string
	URL             string
}

func (e *openAIImageStatusError) Error() string {
	if e == nil {
		return "openai image backend request failed"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("openai image backend request failed: status %d", e.StatusCode)
	}
	return "openai image backend request failed"
}

func newOpenAIImageStatusError(resp *req.Response, fallback string, errorBodyReadLimit int64) error {
	if resp == nil {
		if strings.TrimSpace(fallback) == "" {
			fallback = "openai image backend request failed"
		}
		return fmt.Errorf("%s", fallback)
	}

	statusCode := resp.StatusCode
	headers := http.Header(nil)
	requestID := ""
	requestURL := ""
	body := []byte(nil)

	if resp.Response != nil {
		headers = resp.Header.Clone()
		requestID = strings.TrimSpace(resp.Header.Get("x-request-id"))
		if resp.Request != nil && resp.Request.URL != nil {
			requestURL = resp.Request.URL.String()
		}
		if resp.Body != nil {
			if errorBodyReadLimit <= 0 {
				errorBodyReadLimit = openAIUpstreamErrorBodyReadLimit
			}
			body, _ = io.ReadAll(io.LimitReader(resp.Body, errorBodyReadLimit))
			_ = resp.Body.Close()
		}
	}

	message := sanitizeUpstreamErrorMessage(extractUpstreamErrorMessage(body))
	if message == "" {
		prefix := strings.TrimSpace(fallback)
		if prefix == "" {
			prefix = "openai image backend request failed"
		}
		message = fmt.Sprintf("%s: status %d", prefix, statusCode)
	}

	return &openAIImageStatusError{
		StatusCode:      statusCode,
		Message:         message,
		ResponseBody:    body,
		ResponseHeaders: headers,
		RequestID:       requestID,
		URL:             requestURL,
	}
}

func isOpenAIImageTransientConversationNotFoundError(err error) bool {
	statusErr, ok := err.(*openAIImageStatusError)
	if !ok || statusErr == nil || statusErr.StatusCode != http.StatusNotFound {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(statusErr.Message))
	if strings.Contains(msg, "conversation_not_found") {
		return true
	}
	if strings.Contains(msg, "conversation") && strings.Contains(msg, "not found") {
		return true
	}
	bodyMsg := strings.ToLower(strings.TrimSpace(extractUpstreamErrorMessage(statusErr.ResponseBody)))
	if strings.Contains(bodyMsg, "conversation_not_found") {
		return true
	}
	return strings.Contains(bodyMsg, "conversation") && strings.Contains(bodyMsg, "not found")
}

func cloneHTTPHeader(src http.Header) http.Header {
	dst := make(http.Header, len(src))
	for key, values := range src {
		copied := make([]string, len(values))
		copy(copied, values)
		dst[key] = copied
	}
	return dst
}

func headerToMap(header http.Header) map[string]string {
	if len(header) == 0 {
		return nil
	}
	result := make(map[string]string, len(header))
	for key, values := range header {
		if len(values) == 0 {
			continue
		}
		result[key] = values[0]
	}
	return result
}

func dedupeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
