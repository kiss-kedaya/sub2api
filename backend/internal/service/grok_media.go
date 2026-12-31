package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type GrokMediaEndpoint string

const (
	GrokMediaEndpointImagesGenerations       GrokMediaEndpoint = "images_generations"
	GrokMediaEndpointImagesEdits             GrokMediaEndpoint = "images_edits"
	GrokMediaEndpointVideosGenerations       GrokMediaEndpoint = "videos_generations"
	GrokMediaEndpointVideosEdits             GrokMediaEndpoint = "videos_edits"
	GrokMediaEndpointVideosExtensions        GrokMediaEndpoint = "videos_extensions"
	GrokMediaEndpointVideoStatus             GrokMediaEndpoint = "video_status"
	GrokMediaEndpointVideoContent            GrokMediaEndpoint = "video_content"
	GrokMediaEndpointVideoGenerationsStatus  GrokMediaEndpoint = "video_generations_status"
	GrokMediaEndpointVideoGenerationsContent GrokMediaEndpoint = "video_generations_content"

	// Official xAI Imagine image-edit limit.
	grokMediaMaxEditSourceImages = 3
)

func (e GrokMediaEndpoint) RequiresRequestBody() bool {
	return !e.IsVideoLookupRequest()
}

func (e GrokMediaEndpoint) IsVideoLookupRequest() bool {
	return e.IsSeedance() && e != SeedanceEndpointCreate || e.IsMiniMaxH3() && e != MiniMaxH3EndpointCreate || e == GrokMediaEndpointVideoStatus || e == GrokMediaEndpointVideoContent || e == GrokMediaEndpointVideoGenerationsStatus || e == GrokMediaEndpointVideoGenerationsContent
}

func (e GrokMediaEndpoint) IsGenerationRequest() bool {
	switch e {
	case SeedanceEndpointCreate, MiniMaxH3EndpointCreate, GrokMediaEndpointImagesGenerations, GrokMediaEndpointImagesEdits, GrokMediaEndpointVideosGenerations, GrokMediaEndpointVideosEdits, GrokMediaEndpointVideosExtensions:
		return true
	default:
		return false
	}
}

// IsImageGenerationRequest reports whether the endpoint is a synchronous image
// generation/edit, whose full billing parameters (count, size tier) are known
// at request time. Video generation is asynchronous and settled after a status
// lookup, so it is deliberately excluded from the synchronous preauth path.
func (e GrokMediaEndpoint) IsImageGenerationRequest() bool {
	switch e {
	case GrokMediaEndpointImagesGenerations, GrokMediaEndpointImagesEdits:
		return true
	default:
		return false
	}
}

type grokMediaInputRef struct {
	URL         string
	Upload      *OpenAIImagesUpload
	IsReference bool
}

type GrokMediaRequestInfo struct {
	Model           string
	Prompt          string
	Quality         string
	N               int
	Size            string
	SizeTier        string
	AspectRatio     string
	ImageResolution string
	Resolution      string
	ResolutionErr   error
	DurationSeconds int
	WithAudio       bool
	InputImageCount int
	HasInputVideo   bool
	InputImageURLs  []string
	MaskImageURL    string
	Uploads         []OpenAIImagesUpload
	MaskUpload      *OpenAIImagesUpload
	orderedInputs   []grokMediaInputRef
	ParseErr        error
}

// TotalInputImageCount returns the total number of input images (first/last frames
// and reference images, both URLs and multipart uploads) detected in the request.
func (r GrokMediaRequestInfo) TotalInputImageCount() int {
	if n := len(r.InputImageURLs) + len(r.Uploads); n > r.InputImageCount {
		return n
	}
	return r.InputImageCount
}

func (r GrokMediaRequestInfo) orderedImageObjects() ([]map[string]string, error) {
	if len(r.orderedInputs) > 0 {
		images := make([]map[string]string, 0, len(r.orderedInputs))
		appendRef := func(ref grokMediaInputRef) error {
			if ref.Upload != nil {
				dataURL, err := openAIImageUploadToDataURL(*ref.Upload)
				if err != nil {
					return err
				}
				images = append(images, grokMediaImageObject(dataURL))
				return nil
			}
			if imageURL := strings.TrimSpace(ref.URL); imageURL != "" {
				images = append(images, grokMediaImageObject(imageURL))
			}
			return nil
		}
		// Keep primary/source inputs ahead of explicit reference_image* fields while
		// preserving the client's arrival order within each group.
		for _, ref := range r.orderedInputs {
			if !ref.IsReference {
				if err := appendRef(ref); err != nil {
					return nil, err
				}
			}
		}
		for _, ref := range r.orderedInputs {
			if ref.IsReference {
				if err := appendRef(ref); err != nil {
					return nil, err
				}
			}
		}
		return images, nil
	}
	images := make([]map[string]string, 0, len(r.InputImageURLs)+len(r.Uploads))
	for _, upload := range r.Uploads {
		dataURL, err := openAIImageUploadToDataURL(upload)
		if err != nil {
			return nil, err
		}
		images = append(images, grokMediaImageObject(dataURL))
	}
	for _, imageURL := range r.InputImageURLs {
		if imageURL = strings.TrimSpace(imageURL); imageURL != "" {
			images = append(images, grokMediaImageObject(imageURL))
		}
	}
	return images, nil
}

func (r GrokMediaRequestInfo) ModerationBody() []byte {
	payload := map[string]any{}
	if prompt := strings.TrimSpace(r.Prompt); prompt != "" {
		payload["prompt"] = prompt
	}

	images := make([]map[string]string, 0, len(r.InputImageURLs)+len(r.Uploads)+1)
	for _, imageURL := range r.InputImageURLs {
		if imageURL = strings.TrimSpace(imageURL); imageURL != "" {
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

func (e GrokMediaEndpoint) httpMethod() string {
	if e.IsVideoLookupRequest() {
		return http.MethodGet
	}
	return http.MethodPost
}

func ExtractGrokMediaModel(contentType string, body []byte) string {
	return ParseGrokMediaRequest(contentType, body).Model
}

func ParseGrokMediaRequest(contentType string, body []byte) GrokMediaRequestInfo {
	info := GrokMediaRequestInfo{N: 1}
	if validJSON(body) {
		parseGrokMediaJSONRequest(body, &info)
	} else {
		parseGrokMediaMultipartRequest(contentType, body, &info)
	}
	info.Model = strings.TrimSpace(info.Model)
	info.Prompt = strings.TrimSpace(info.Prompt)
	info.Size = strings.TrimSpace(info.Size)
	info.SizeTier = NormalizeImageBillingTierOrDefault(info.Size)
	info.AspectRatio = strings.TrimSpace(info.AspectRatio)
	info.ImageResolution = grokImagineImageResolution(info.ImageResolution)
	info.Resolution = NormalizeVideoBillingResolutionForModel(info.Model, info.Resolution)
	info.DurationSeconds = NormalizeVideoBillingDurationSecondsOrDefault(info.DurationSeconds)
	if info.N <= 0 {
		info.N = 1
	}
	if n := len(info.InputImageURLs) + len(info.Uploads); n > info.InputImageCount {
		info.InputImageCount = n
	}
	return info
}

func parseGrokMediaJSONRequest(body []byte, info *GrokMediaRequestInfo) {
	if info == nil {
		return
	}
	info.Model = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	info.Prompt = strings.TrimSpace(gjson.GetBytes(body, "prompt").String())
	info.Quality = strings.TrimSpace(gjson.GetBytes(body, "quality").String())
	info.Size = strings.TrimSpace(gjson.GetBytes(body, "size").String())
	info.AspectRatio = strings.TrimSpace(gjson.GetBytes(body, "aspect_ratio").String())
	assignGrokMediaResolution(strings.TrimSpace(gjson.GetBytes(body, "resolution").String()), info)
	if strings.TrimSpace(info.Resolution) == "" && strings.TrimSpace(info.ImageResolution) == "" {
		assignGrokMediaResolution(strings.TrimSpace(gjson.GetBytes(body, "resolution_name").String()), info)
	}
	if duration := gjson.GetBytes(body, "duration"); duration.Exists() && duration.Type == gjson.Number {
		info.DurationSeconds = int(duration.Int())
	} else if seconds := parseGrokMediaDurationValue(gjson.GetBytes(body, "seconds")); seconds > 0 {
		info.DurationSeconds = seconds
	}
	if n := gjson.GetBytes(body, "n"); n.Exists() && n.Type == gjson.Number {
		info.N = int(n.Int())
	}
	// Grok Imagine Video strips generate_audio before forwarding (applyGrokImagineVideoGeometry),
	// so only parse audio flags for non-Grok video models whose forwarded body carries the flag.
	if CanonicalGrokImagineVideoPriceFamily(info.Model) == "" {
		info.WithAudio = parseVideoWithAudioFlag(body)
	}
	appendJSONImageURLs := func(value gjson.Result) {
		if !value.Exists() {
			return
		}
		switch {
		case value.IsArray():
			for _, item := range value.Array() {
				if imageURL := extractGrokMediaImageURL(item); imageURL != "" {
					info.InputImageURLs = append(info.InputImageURLs, imageURL)
				}
			}
		default:
			if imageURL := extractGrokMediaImageURL(value); imageURL != "" {
				info.InputImageURLs = append(info.InputImageURLs, imageURL)
			}
		}
	}
	appendJSONImageURLs(gjson.GetBytes(body, "image"))
	appendJSONImageURLs(gjson.GetBytes(body, "images"))
	appendJSONImageURLs(gjson.GetBytes(body, "reference_images"))
	appendJSONImageURLs(gjson.GetBytes(body, "first_frame"))
	appendJSONImageURLs(gjson.GetBytes(body, "last_frame"))
	for _, item := range gjson.GetBytes(body, "metadata.content").Array() {
		itemType := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
		switch itemType {
		case "image_url":
			if imageURL := extractGrokMediaImageURL(item); imageURL != "" {
				info.InputImageURLs = append(info.InputImageURLs, imageURL)
			} else {
				info.InputImageCount++
			}
		case "video_url":
			info.HasInputVideo = true
		default:
			hasVid, err := inspectJSONVideoValue(item.Get("video_url"))
			if err != nil {
				info.ParseErr = err
				return
			}
			if hasVid {
				info.HasInputVideo = true
			}
		}
	}
	for _, field := range []string{"video", "video_url", "reference_video", "base_video", "input_video", "reference_videos"} {
		hasVid, err := inspectJSONVideoValue(gjson.GetBytes(body, field))
		if err != nil {
			info.ParseErr = err
			return
		}
		if hasVid {
			info.HasInputVideo = true
		}
	}
	info.MaskImageURL = extractGrokMediaImageURL(gjson.GetBytes(body, "mask"))
}

func extractGrokMediaImageURL(value gjson.Result) string {
	if !value.Exists() {
		return ""
	}
	if value.Type == gjson.String {
		return strings.TrimSpace(value.String())
	}
	if imageURL := strings.TrimSpace(value.Get("url").String()); imageURL != "" {
		return imageURL
	}
	if nested := value.Get("image_url"); nested.Exists() {
		if nested.Type == gjson.String {
			return strings.TrimSpace(nested.String())
		}
		if imageURL := strings.TrimSpace(nested.Get("url").String()); imageURL != "" {
			return imageURL
		}
	}
	return strings.TrimSpace(value.Get("image_url").String())
}

func grokMediaImageObject(imageURL string) map[string]string {
	return map[string]string{"url": imageURL, "type": "image_url"}
}

func isGrokMediaReferenceImageField(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "reference_image" ||
		lower == "reference_images" ||
		strings.HasPrefix(lower, "reference_images[")
}

func isGrokMediaImageUploadField(name string) bool {
	if isOpenAIImagesMultipartImageField(name) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "input_reference", "first_frame", "last_frame":
		return true
	default:
		return false
	}
}

func parseGrokMediaMultipartRequest(contentType string, body []byte, info *GrokMediaRequestInfo) {
	if info == nil {
		return
	}
	mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		return
	}
	boundary := strings.TrimSpace(params["boundary"])
	if boundary == "" {
		return
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return
		}
		if err != nil {
			return
		}
		name := strings.TrimSpace(part.FormName())
		if name == "" {
			_ = part.Close()
			continue
		}
		data, err := io.ReadAll(io.LimitReader(part, openAIImageMaxUploadPartSize+1))
		_ = part.Close()
		if err != nil {
			return
		}
		if int64(len(data)) > openAIImageMaxUploadPartSize {
			info.ParseErr = fmt.Errorf("multipart field %s exceeds maximum size of %d bytes", name, openAIImageMaxUploadPartSize)
			return
		}
		fileName := strings.TrimSpace(part.FileName())
		partContentType := strings.TrimSpace(part.Header.Get("Content-Type"))
		if fileName != "" {
			upload := OpenAIImagesUpload{
				FieldName:   name,
				FileName:    fileName,
				ContentType: partContentType,
				Data:        data,
			}
			if strings.EqualFold(name, "mask") {
				info.MaskUpload = &upload
				continue
			}
			if strings.HasPrefix(strings.ToLower(partContentType), "video/") || isMiniMaxH3VideoUploadField(name) || isVideoFileExtension(fileName) {
				info.HasInputVideo = true
				continue
			}
			if isGrokMediaImageUploadField(name) {
				info.Uploads = append(info.Uploads, upload)
				uploadCopy := upload
				info.orderedInputs = append(info.orderedInputs, grokMediaInputRef{
					Upload:      &uploadCopy,
					IsReference: isGrokMediaReferenceImageField(name),
				})
			}
			continue
		}

		if strings.EqualFold(name, "metadata") {
			trimmed := bytes.TrimSpace(data)
			if len(trimmed) > 0 && validJSON(trimmed) {
				parsed := gjson.ParseBytes(trimmed)
				if parsed.IsObject() {
					if err := collectMiniMaxH3MetadataContent(parsed, info); err != nil {
						info.ParseErr = err
						return
					}
				}
			}
			continue
		}
		if isMiniMaxH3VideoUploadField(strings.ToLower(name)) || strings.HasPrefix(strings.ToLower(partContentType), "video/") {
			if strings.HasPrefix(strings.ToLower(partContentType), "video/") || strings.TrimSpace(string(data)) != "" {
				info.HasInputVideo = true
			}
			continue
		}
		if strings.EqualFold(name, "mask") || strings.EqualFold(name, "mask_image_url") {
			if upload, ok := multipartUploadFromRawBytes(name, "mask", partContentType, data); ok {
				info.MaskUpload = &upload
				continue
			}
			value := strings.TrimSpace(string(data))
			if value != "" {
				if (strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[") || strings.HasPrefix(value, "\"")) && validJSONStringBytes(value) {
					if extracted := extractGrokMediaImageURL(gjson.Parse(value)); extracted != "" {
						info.MaskImageURL = extracted
					}
				} else {
					info.MaskImageURL = value
				}
			}
			continue
		}
		if isGrokMediaImageUploadField(name) || strings.EqualFold(name, "image_url") {
			isRef := isGrokMediaReferenceImageField(name)
			if upload, ok := multipartUploadFromRawBytes(name, "image", partContentType, data); ok {
				info.Uploads = append(info.Uploads, upload)
				uploadCopy := upload
				info.orderedInputs = append(info.orderedInputs, grokMediaInputRef{
					Upload:      &uploadCopy,
					IsReference: isRef,
				})
				continue
			}
			value := strings.TrimSpace(string(data))
			if value != "" {
				if (strings.HasPrefix(value, "[") || strings.HasPrefix(value, "{") || strings.HasPrefix(value, "\"")) && validJSONStringBytes(value) {
					parsed := gjson.Parse(value)
					if parsed.IsArray() {
						for _, item := range parsed.Array() {
							hasVid, vidErr := inspectJSONVideoValue(item.Get("video_url"))
							if vidErr != nil {
								info.ParseErr = vidErr
								return
							}
							if strings.EqualFold(strings.TrimSpace(item.Get("type").String()), "video_url") || hasVid {
								info.HasInputVideo = true
								continue
							}
							if extracted := extractGrokMediaImageURL(item); extracted != "" {
								info.InputImageURLs = append(info.InputImageURLs, extracted)
								info.orderedInputs = append(info.orderedInputs, grokMediaInputRef{URL: extracted, IsReference: isRef})
							}
						}
					} else {
						hasVid, vidErr := inspectJSONVideoValue(parsed.Get("video_url"))
						if vidErr != nil {
							info.ParseErr = vidErr
							return
						}
						if strings.EqualFold(strings.TrimSpace(parsed.Get("type").String()), "video_url") || hasVid {
							info.HasInputVideo = true
						} else if extracted := extractGrokMediaImageURL(parsed); extracted != "" {
							info.InputImageURLs = append(info.InputImageURLs, extracted)
							info.orderedInputs = append(info.orderedInputs, grokMediaInputRef{URL: extracted, IsReference: isRef})
						}
					}
				} else {
					info.InputImageURLs = append(info.InputImageURLs, value)
					info.orderedInputs = append(info.orderedInputs, grokMediaInputRef{URL: value, IsReference: isRef})
				}
			}
			continue
		}

		value := strings.TrimSpace(string(data))
		switch name {
		case "model":
			info.Model = value
		case "prompt":
			info.Prompt = value
		case "quality":
			info.Quality = value
		case "size":
			info.Size = value
		case "aspect_ratio":
			info.AspectRatio = value
		case "resolution", "resolution_name":
			assignGrokMediaResolution(value, info)
		case "duration", "seconds":
			if duration, err := strconv.Atoi(value); err == nil {
				info.DurationSeconds = duration
			}
		case "n":
			if n, err := strconv.Atoi(value); err == nil {
				info.N = n
			}
		}
	}
}

type grokVideoBindOwnerKey struct{}

// GrokVideoBindOwner identifies the API key that created a Grok video job so
// status/content lookups can reuse the same upstream account.
type GrokVideoBindOwner struct {
	GroupID          *int64
	UserID           int64
	APIKeyID         int64
	PendingBilling   *GrokVideoPendingBilling
	OnAccepted       func(context.Context, string, GrokVideoPendingBilling) error
	OnRequestStarted func()
	OnRejected       func(context.Context) error
}

func ContextWithGrokVideoBindOwner(ctx context.Context, owner GrokVideoBindOwner) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, grokVideoBindOwnerKey{}, owner)
}

func grokVideoBindOwnerFrom(ctx context.Context) (GrokVideoBindOwner, bool) {
	if ctx == nil {
		return GrokVideoBindOwner{}, false
	}
	owner, ok := ctx.Value(grokVideoBindOwnerKey{}).(GrokVideoBindOwner)
	return owner, ok && owner.UserID > 0 && owner.APIKeyID > 0
}

type grokVideoLocalBinding struct {
	AccountID int64
	Account   *Account
	ExpiresAt time.Time
}

const (
	grokVideoLocalBindingsMaxEntries = 8192
	grokVideoAccountsByIDMaxEntries  = 4096
)

var (
	grokVideoLocalBindings        sync.Map
	grokVideoAccountsByID         sync.Map
	grokVideoLocalBindingsOps     atomic.Uint64
	grokVideoAccountsByIDOps      atomic.Uint64
	grokVideoLocalBindingsPruneMu sync.Mutex
	grokVideoAccountsByIDPruneMu  sync.Mutex
)

func grokVideoLocalBindingKey(groupID, userID, apiKeyID int64, requestID string) string {
	return fmt.Sprintf("%d:%d:%d:%s", groupID, userID, apiKeyID, strings.TrimSpace(requestID))
}

func pruneGrokVideoLocalBindings(now time.Time) {
	if !grokVideoLocalBindingsPruneMu.TryLock() {
		return
	}
	defer grokVideoLocalBindingsPruneMu.Unlock()
	kept := 0
	grokVideoLocalBindings.Range(func(k, v any) bool {
		entry, ok := v.(grokVideoLocalBinding)
		if !ok || now.After(entry.ExpiresAt) || entry.AccountID <= 0 {
			grokVideoLocalBindings.Delete(k)
			return true
		}
		kept++
		if kept > grokVideoLocalBindingsMaxEntries {
			grokVideoLocalBindings.Delete(k)
		}
		return true
	})
}

func pruneGrokVideoAccountsByID() {
	if !grokVideoAccountsByIDPruneMu.TryLock() {
		return
	}
	defer grokVideoAccountsByIDPruneMu.Unlock()
	kept := 0
	grokVideoAccountsByID.Range(func(k, _ any) bool {
		kept++
		if kept > grokVideoAccountsByIDMaxEntries {
			grokVideoAccountsByID.Delete(k)
		}
		return true
	})
}

func rememberGrokVideoAccount(groupID, userID, apiKeyID int64, requestID string, account *Account, ttl time.Duration) {
	if account == nil || account.ID <= 0 || userID <= 0 || apiKeyID <= 0 || strings.TrimSpace(requestID) == "" {
		return
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	now := time.Now()
	grokVideoLocalBindings.Store(grokVideoLocalBindingKey(groupID, userID, apiKeyID, requestID), grokVideoLocalBinding{
		AccountID: account.ID,
		Account:   account,
		ExpiresAt: now.Add(ttl),
	})
	if grokVideoLocalBindingsOps.Add(1)&511 == 0 {
		pruneGrokVideoLocalBindings(now)
	}
	grokVideoAccountsByID.Store(account.ID, account)
	if grokVideoAccountsByIDOps.Add(1)&511 == 0 {
		pruneGrokVideoAccountsByID()
	}
}

func recallGrokVideoAccountID(groupID, userID, apiKeyID int64, requestID string) int64 {
	key := grokVideoLocalBindingKey(groupID, userID, apiKeyID, requestID)
	raw, ok := grokVideoLocalBindings.Load(key)
	if !ok {
		return 0
	}
	entry, ok := raw.(grokVideoLocalBinding)
	if !ok || time.Now().After(entry.ExpiresAt) || entry.AccountID <= 0 {
		grokVideoLocalBindings.Delete(key)
		return 0
	}
	return entry.AccountID
}

func recallGrokVideoAccountByID(accountID int64) *Account {
	if accountID <= 0 {
		return nil
	}
	raw, ok := grokVideoAccountsByID.Load(accountID)
	if !ok {
		return nil
	}
	account, ok := raw.(*Account)
	if !ok || account == nil || account.Platform != PlatformGrok {
		return nil
	}
	return account
}

func GrokMediaVideoRequestSessionHash(requestID string, userID, apiKeyID int64) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" || userID <= 0 || apiKeyID <= 0 {
		return ""
	}
	ownerSeed := fmt.Sprintf("%d:%d:%s", userID, apiKeyID, requestID)
	return "grok-video:" + DeriveSessionHashFromSeed(ownerSeed)
}

func (s *OpenAIGatewayService) BindGrokMediaVideoRequestAccount(
	ctx context.Context,
	groupID *int64,
	requestID string,
	userID, apiKeyID, accountID int64,
) error {
	if accountID <= 0 || userID <= 0 || apiKeyID <= 0 || strings.TrimSpace(requestID) == "" {
		return fmt.Errorf("grok video request binding is invalid")
	}
	ttl := grokVideoPendingBillingTTL(nil)
	if s != nil {
		ttl = grokVideoPendingBillingTTL(s.cfg)
		if s.cfg != nil && s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds > 0 {
			if sticky := time.Duration(s.cfg.Gateway.OpenAIWS.StickySessionTTLSeconds) * time.Second; sticky > ttl {
				ttl = sticky
			}
		}
	}
	if account := recallGrokVideoAccountByID(accountID); account != nil {
		rememberGrokVideoAccount(derefGroupID(groupID), userID, apiKeyID, requestID, account, ttl)
	}
	if s == nil || s.cache == nil {
		return nil
	}
	sessionHash := GrokMediaVideoRequestSessionHash(requestID, userID, apiKeyID)
	cacheKey := s.openAISessionCacheKey(sessionHash)
	if cacheKey == "" {
		return nil
	}
	group := derefGroupID(groupID)
	err := s.cache.SetSessionAccountID(ctx, group, cacheKey, accountID, ttl)
	if group != 0 {
		_ = s.cache.SetSessionAccountID(ctx, 0, cacheKey, accountID, ttl)
	}
	return err
}

func (s *OpenAIGatewayService) ResolveGrokMediaVideoRequestAccount(
	ctx context.Context,
	groupID *int64,
	requestID string,
	userID, apiKeyID int64,
) (int64, error) {
	if id := recallGrokVideoAccountID(derefGroupID(groupID), userID, apiKeyID, requestID); id > 0 {
		return id, nil
	}
	if s == nil || s.cache == nil {
		return 0, fmt.Errorf("grok video request binding cache is unavailable")
	}
	cacheKey := s.openAISessionCacheKey(GrokMediaVideoRequestSessionHash(requestID, userID, apiKeyID))
	if cacheKey == "" {
		return 0, fmt.Errorf("grok video request binding is invalid")
	}
	id, err := s.cache.GetSessionAccountID(ctx, derefGroupID(groupID), cacheKey)
	if id > 0 {
		return id, err
	}
	return 0, err
}

// ErrGrokVideoSourceUnavailable means a known task's original account has been
// removed or no longer supports Grok. It is distinct from a missing task and
// from a temporary failure reading the account repository.
var ErrGrokVideoSourceUnavailable = errors.New("grok video source account is unavailable")

func (s *OpenAIGatewayService) GetGrokMediaBoundAccount(ctx context.Context, accountID int64) (*Account, error) {
	return s.GetVideoProviderBoundAccount(ctx, accountID, "")
}

func (s *OpenAIGatewayService) GetVideoProviderBoundAccount(ctx context.Context, accountID int64, provider string) (*Account, error) {
	if accountID <= 0 {
		return nil, fmt.Errorf("bound grok media account is invalid")
	}
	if s == nil {
		return nil, fmt.Errorf("account repository is unavailable")
	}
	// A warm process must honor the same deletion/credential changes as a cold
	// one. The local create-time pointer is only a fallback for services without
	// an authoritative account source (for example standalone fixtures).
	if s.schedulerSnapshot == nil && s.accountRepo == nil {
		if account := recallGrokVideoAccountByID(accountID); videoProviderAccountMatches(account, provider) {
			return account, nil
		}
		return nil, fmt.Errorf("account repository is unavailable")
	}
	var account *Account
	var err error
	if s.schedulerSnapshot != nil {
		account, err = s.schedulerSnapshot.GetAccount(ctx, accountID)
		if err != nil && s.accountRepo == nil {
			return nil, err
		}
	}
	if account == nil && s.accountRepo != nil {
		account, err = s.accountRepo.GetByID(ctx, accountID)
		if err != nil {
			if errors.Is(err, ErrAccountNotFound) {
				return nil, fmt.Errorf("%w: %w", ErrGrokVideoSourceUnavailable, err)
			}
			return nil, err
		}
	}
	if !videoProviderAccountMatches(account, provider) {
		return nil, ErrGrokVideoSourceUnavailable
	}
	return account, nil
}

// SelectGrokMediaVideoRequestAccount only admits the already authenticated
// task owner. Generic sticky fallback can query another account and overwrite
// the ownership key; video lookups must neither escape nor refresh that key.
func (s *OpenAIGatewayService) SelectGrokMediaVideoRequestAccount(
	ctx context.Context, groupID *int64, sessionHash string, accountID int64, requestedModel string,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	decision := OpenAIAccountScheduleDecision{Layer: openAIAccountScheduleLayerSessionSticky}
	if accountID <= 0 || strings.TrimSpace(sessionHash) == "" {
		return nil, decision, ErrNoAvailableAccounts
	}
	ctx = s.withOpenAIGroupPrivacyRequirement(WithOpenAIProfitControlSuppressed(ctx), groupID)
	scheduler := &defaultOpenAIAccountScheduler{service: s}
	selection, _, err := scheduler.selectBySessionHash(ctx, OpenAIAccountScheduleRequest{
		GroupID: groupID, Platform: PlatformGrok, SessionHash: sessionHash,
		StickyAccountID: accountID, PreserveStickyBinding: true, DisableStickyEscape: true,
		RequestedModel: requestedModel, RequiredTransport: OpenAIUpstreamTransportHTTPSSE,
		RequirePrivacySet: s.openAIGroupRequiresPrivacySet(ctx, groupID),
	})
	if err != nil {
		return nil, decision, err
	}
	if selection == nil || selection.Account == nil {
		return nil, decision, ErrNoAvailableAccounts
	}
	decision.StickySessionHit = true
	decision.SelectedAccountID = selection.Account.ID
	decision.SelectedAccountType = selection.Account.Type
	return selection, decision, nil
}

// GrokVideoPendingBilling is the create-time snapshot used when status polling
// first observes a completed video URL. Status may omit model/duration; we fall
// back to this snapshot, then defaults.
type GrokVideoPendingBilling struct {
	Provider          string   `json:"provider,omitempty"`
	MiniMaxH3BaseCost *float64 `json:"minimax_h3_base_cost,omitempty"`
	DurableJobID      string   `json:"durable_job_id,omitempty"`
	Model             string   `json:"model"`
	BillingModel      string   `json:"billing_model,omitempty"`
	UpstreamModel     string   `json:"upstream_model,omitempty"`
	// GroupID is the smart-route group selected for the create request. The
	// authenticated API key's primary group is not authoritative after routing.
	GroupID                  int64    `json:"group_id,omitempty"`
	BindingGroupID           int64    `json:"binding_group_id,omitempty"`
	VideoResolution          string   `json:"video_resolution,omitempty"`
	VideoDurationSeconds     int      `json:"video_duration_seconds,omitempty"`
	VideoWithAudio           bool     `json:"video_with_audio,omitempty"`
	VideoInputImageCount     int      `json:"video_input_image_count,omitempty"`
	VideoInputImageSurcharge *float64 `json:"video_input_image_surcharge,omitempty"`
	HasInputVideo            bool     `json:"has_input_video,omitempty"`
	InputVideoConfigured     bool     `json:"input_video_configured,omitempty"`
	InputVideoUnitPrice      *float64 `json:"input_video_unit_price,omitempty"`
	InputVideoReserveSeconds int      `json:"input_video_reserve_seconds,omitempty"`
	VideoTimeMultiplier      *float64 `json:"video_time_multiplier,omitempty"`
	VideoAddonsFrozen        bool     `json:"video_addons_frozen,omitempty"`
	OriginalModel            string   `json:"original_model,omitempty"`
	// CreatedAt is when the gateway accepted the async create (RFC3339Nano UTC).
	// duration_ms for deferred billing is measured from this instant until the
	// first official done+video.url observation (status poll or content download),
	// not the latency of that single discovery request alone.
	CreatedAt string `json:"created_at,omitempty"`
}

// GrokVideoPendingCreatedAtNow formats a create-accept timestamp for pending billing.
func GrokVideoPendingCreatedAtNow() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// GrokVideoE2EDuration returns wall time from create accept to discovery of completion.
// Returns 0 when CreatedAt is missing or unparseable (caller keeps poll-only Duration).
func GrokVideoE2EDuration(createdAt string, discoveredAt time.Time) time.Duration {
	createdAt = strings.TrimSpace(createdAt)
	if createdAt == "" {
		return 0
	}
	if discoveredAt.IsZero() {
		discoveredAt = time.Now()
	}
	var created time.Time
	var err error
	if created, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
		if created, err = time.Parse(time.RFC3339, createdAt); err != nil {
			return 0
		}
	}
	if created.IsZero() {
		return 0
	}
	d := discoveredAt.Sub(created)
	if d < 0 {
		return 0
	}
	return d
}

func grokVideoPendingBillingKey(requestID string, userID, apiKeyID int64) string {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" || userID <= 0 || apiKeyID <= 0 {
		return ""
	}
	return fmt.Sprintf("%d:%d:%s", userID, apiKeyID, requestID)
}

func grokVideoPendingBillingTTL(cfg *config.Config) time.Duration {
	// Video generation can take several minutes; keep create-time pricing for a day.
	_ = cfg
	return 24 * time.Hour
}

func grokVideoBilledClaimTTL(cfg *config.Config) time.Duration {
	_ = cfg
	return 48 * time.Hour
}

// StoreGrokVideoPendingBilling persists create-time billing params for deferred status billing.
func (s *OpenAIGatewayService) StoreGrokVideoPendingBilling(
	ctx context.Context,
	requestID string,
	userID, apiKeyID int64,
	pending GrokVideoPendingBilling,
) error {
	if s == nil || s.cache == nil {
		return fmt.Errorf("grok video pending billing cache is unavailable")
	}
	key := grokVideoPendingBillingKey(requestID, userID, apiKeyID)
	if key == "" {
		return fmt.Errorf("grok video pending billing key is invalid")
	}
	pending.Model = strings.TrimSpace(pending.Model)
	pending.BillingModel = strings.TrimSpace(pending.BillingModel)
	pending.UpstreamModel = strings.TrimSpace(pending.UpstreamModel)
	pending.OriginalModel = strings.TrimSpace(pending.OriginalModel)
	if pending.VideoResolution != "" {
		pending.VideoResolution = NormalizeVideoBillingResolutionForProvider(pending.Provider, firstNonEmptyString(pending.BillingModel, pending.Model), pending.VideoResolution)
	}
	if pending.VideoDurationSeconds > 0 {
		pending.VideoDurationSeconds = NormalizeVideoBillingDurationSecondsForProvider(pending.Provider, pending.VideoDurationSeconds)
	}
	// Always stamp create-accept time when missing so deferred duration_ms is E2E.
	if strings.TrimSpace(pending.CreatedAt) == "" {
		pending.CreatedAt = GrokVideoPendingCreatedAtNow()
	} else {
		pending.CreatedAt = strings.TrimSpace(pending.CreatedAt)
	}
	payload, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return s.cache.SetGrokVideoPendingBilling(ctx, key, payload, grokVideoPendingBillingTTL(s.cfg))
}

// LoadGrokVideoPendingBilling returns the create-time snapshot (may be nil on miss).
func (s *OpenAIGatewayService) LoadGrokVideoPendingBilling(
	ctx context.Context,
	requestID string,
	userID, apiKeyID int64,
) (*GrokVideoPendingBilling, error) {
	if s == nil || s.cache == nil {
		return nil, fmt.Errorf("grok video pending billing cache is unavailable")
	}
	key := grokVideoPendingBillingKey(requestID, userID, apiKeyID)
	if key == "" {
		return nil, fmt.Errorf("grok video pending billing key is invalid")
	}
	payload, err := s.cache.GetGrokVideoPendingBilling(ctx, key)
	if err != nil || len(payload) == 0 {
		return nil, err
	}
	var pending GrokVideoPendingBilling
	if err := json.Unmarshal(payload, &pending); err != nil {
		return nil, err
	}
	return &pending, nil
}

// ClaimGrokVideoBilling returns true once for a completed video request so status
// polls do not double-bill. Fail-closed: claim errors are treated as already billed.
func (s *OpenAIGatewayService) ClaimGrokVideoBilling(
	ctx context.Context,
	requestID string,
	userID, apiKeyID int64,
) (bool, error) {
	if s == nil || s.cache == nil {
		return false, fmt.Errorf("grok video billing claim cache is unavailable")
	}
	key := grokVideoPendingBillingKey(requestID, userID, apiKeyID)
	if key == "" {
		return false, fmt.Errorf("grok video billing claim key is invalid")
	}
	return s.cache.ClaimGrokVideoBilled(ctx, key, grokVideoBilledClaimTTL(s.cfg))
}

// ReleaseGrokVideoBilling clears a claim after a failed durable RecordUsage so a
// later status/content poll can retry billing.
func (s *OpenAIGatewayService) ReleaseGrokVideoBilling(
	ctx context.Context,
	requestID string,
	userID, apiKeyID int64,
) error {
	if s == nil || s.cache == nil {
		return fmt.Errorf("grok video billing claim cache is unavailable")
	}
	key := grokVideoPendingBillingKey(requestID, userID, apiKeyID)
	if key == "" {
		return fmt.Errorf("grok video billing claim key is invalid")
	}
	return s.cache.ReleaseGrokVideoBilled(ctx, key)
}

// StableGrokVideoBillingRequestID is the durable usage_logs / dedup key for one
// async video task (not the per-poll gateway request id).
func StableGrokVideoBillingRequestID(taskRequestID string) string {
	taskRequestID = strings.TrimSpace(taskRequestID)
	if taskRequestID == "" {
		return ""
	}
	if strings.HasPrefix(taskRequestID, "grok-video:") {
		return taskRequestID
	}
	return "grok-video:" + taskRequestID
}

// Official xAI async video status success shape (docs.x.ai Video Generation):
//
//	{"status":"done","model":"grok-imagine-video-1.5","video":{"url":"...","duration":8,"respect_moderation":true}}
//
// Request may include resolution ("480p"|"720p"|"1080p"); completed status does not
// document a resolution field — bill resolution from the create-time request snapshot.

// IsGrokVideoStatusBillable matches terminal success plus a retrievable asset.
// Providers differ: official docs use status "done" + video.url, while the
// Grok 1.5 relay returns status "completed" + data[].url. Both shapes must be
// treated as billable, otherwise a finished video is never charged and its
// reservation is parked until reconciliation.
func IsGrokVideoStatusBillable(statusBody []byte) bool {
	if len(statusBody) == 0 || !validJSON(statusBody) {
		return false
	}
	if !isGrokVideoTerminalSuccess(statusBody) {
		return false
	}
	return grokVideoStatusURL(statusBody) != ""
}

func isGrokVideoTerminalSuccess(statusBody []byte) bool {
	switch strings.ToLower(strings.TrimSpace(gjson.GetBytes(statusBody, "status").String())) {
	case "done", "succeeded", "success", "completed", "finished":
		return true
	default:
		return false
	}
}

// grokVideoStatusURL returns the first retrievable asset URL across the shapes
// used by the official API (video.url) and the Grok 1.5 relay (data[].url).
func grokVideoStatusURL(statusBody []byte) string {
	for _, path := range []string{"video.url", "data.0.url", "data.url", "url", "output.0.url", "output.url"} {
		if u := strings.TrimSpace(gjson.GetBytes(statusBody, path).String()); u != "" {
			return u
		}
	}
	if data := gjson.GetBytes(statusBody, "data"); data.IsArray() {
		found := ""
		data.ForEach(func(_, item gjson.Result) bool {
			if u := strings.TrimSpace(item.Get("url").String()); u != "" {
				found = u
				return false
			}
			return true
		})
		return found
	}
	return ""
}

// ExtractGrokVideoBillingFromStatusBody builds usage units from an official done status.
// Field priority (official docs):
//   - duration: video.duration (seconds)
//   - model: top-level model
//   - resolution: not in status response → create-time pending snapshot → default 480p
func ExtractGrokVideoBillingFromStatusBody(statusBody []byte, pending *GrokVideoPendingBilling, requestID string) *OpenAIForwardResult {
	if !IsGrokVideoStatusBillable(statusBody) {
		return nil
	}
	model := ""
	billingModel := ""
	upstreamModel := ""
	resolution := ""
	durationSeconds := 0

	if validJSON(statusBody) {
		// Official: top-level model.
		model = strings.TrimSpace(gjson.GetBytes(statusBody, "model").String())
		// duration: official video.duration, or the relay's top-level seconds/duration.
		for _, path := range []string{"video.duration", "seconds", "duration"} {
			v := gjson.GetBytes(statusBody, path)
			if v.Exists() && v.Type == gjson.Number {
				durationSeconds = int(v.Int())
				if durationSeconds == 0 && v.Float() > 0 {
					durationSeconds = int(v.Float())
				}
				if durationSeconds > 0 {
					break
				}
			}
		}
	}
	if pending != nil {
		if model == "" {
			model = firstNonEmpty(pending.BillingModel, pending.Model, pending.OriginalModel)
		}
		if billingModel == "" {
			billingModel = firstNonEmpty(pending.BillingModel, pending.Model)
		}
		if upstreamModel == "" {
			upstreamModel = pending.UpstreamModel
		}
		// Official status has no resolution — always take create request when available.
		resolution = pending.VideoResolution
		if durationSeconds <= 0 {
			durationSeconds = pending.VideoDurationSeconds
		}
	}
	if model == "" {
		// Official default video model family when status omits model.
		model = "grok-imagine-video"
	}
	if billingModel == "" {
		billingModel = model
	}
	// Resolution is request-only per docs; empty → handler applies official default 480p.
	if resolution != "" {
		provider := ""
		if pending != nil {
			provider = pending.Provider
		}
		resolution = NormalizeVideoBillingResolutionForProvider(provider, billingModel, resolution)
	}
	if durationSeconds > 0 {
		durationSeconds = NormalizeVideoBillingDurationSecondsOrDefault(durationSeconds)
	}
	responseID := extractGrokMediaVideoRequestID(statusBody)
	if responseID == "" {
		responseID = strings.TrimSpace(requestID)
	}
	res := &OpenAIForwardResult{
		ResponseID:           responseID,
		Model:                model,
		BillingModel:         billingModel,
		UpstreamModel:        upstreamModel,
		VideoCount:           1,
		VideoResolution:      resolution,
		VideoDurationSeconds: durationSeconds,
		VideoWithAudio:       pending != nil && pending.VideoWithAudio,
		VideoInputSeconds:    parseVideoUsageInputSeconds(statusBody),
	}
	if pending != nil {
		res.VideoProvider = pending.Provider
		res.VideoInputImageCount = pending.VideoInputImageCount
		res.VideoInputImageSurcharge = clonePricingFloat64(pending.VideoInputImageSurcharge)
		res.VideoHasInputVideo = pending.HasInputVideo
		res.VideoInputUnitPrice = clonePricingFloat64(pending.InputVideoUnitPrice)
		res.VideoInputReserveSeconds = pending.InputVideoReserveSeconds
		res.VideoTimeMultiplier = clonePricingFloat64(pending.VideoTimeMultiplier)
		res.VideoAddonsFrozen = pending.VideoAddonsFrozen
	}
	return res
}

func (s *OpenAIGatewayService) ForwardGrokMedia(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	endpoint GrokMediaEndpoint,
	requestID string,
	body []byte,
	contentType string,
) (*OpenAIForwardResult, error) {
	if endpoint.IsSeedance() {
		return s.ForwardSeedance(ctx, c, account, endpoint, requestID, body)
	}
	if endpoint.IsMiniMaxH3() {
		return s.ForwardMiniMaxH3WithContentType(ctx, c, account, endpoint, requestID, body, contentType)
	}

	startTime := time.Now()
	if account == nil {
		return nil, fmt.Errorf("grok account is required")
	}
	if account.Platform != PlatformGrok {
		return nil, fmt.Errorf("account platform %s is not supported for grok media", account.Platform)
	}

	token, _, err := s.getRequestCredential(ctx, c, account)
	if err != nil {
		return nil, err
	}
	if endpoint == GrokMediaEndpointVideoContent || endpoint == GrokMediaEndpointVideoGenerationsContent {
		return s.forwardGrokMediaVideoContent(ctx, c, account, token, requestID, startTime, endpoint)
	}
	targetURL, err := buildGrokMediaURL(account, s.cfg, endpoint, requestID)
	if err != nil {
		return nil, err
	}

	body, contentType, err = prepareGrokMediaForwardBody(endpoint, body, contentType)
	if err != nil {
		return nil, err
	}
	body, contentType, err = normalizeGrokMediaForwardBody(endpoint, body, contentType)
	if err != nil {
		return nil, err
	}
	requestInfo := ParseGrokMediaRequest(contentType, body)
	upstreamModel := requestInfo.Model
	if endpoint.RequiresRequestBody() && validJSON(body) {
		if mappedModel := strings.TrimSpace(account.GetMappedModel(requestInfo.Model)); mappedModel != "" {
			upstreamModel = mappedModel
		}
		if upstreamModel != requestInfo.Model {
			body, err = sjson.SetBytes(body, "model", upstreamModel)
			if err != nil {
				return nil, fmt.Errorf("rewrite grok media account mapped model: %w", err)
			}
		}
	}
	body, contentType, err = sanitizeGrokMediaForwardBody(endpoint, body, contentType)
	if err != nil {
		return nil, err
	}

	var bodyReader io.Reader
	if endpoint.RequiresRequestBody() {
		bodyReader = bytes.NewReader(body)
	}
	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	defer releaseUpstreamCtx()
	upstreamReq, err := http.NewRequestWithContext(upstreamCtx, endpoint.httpMethod(), targetURL, bodyReader)
	if err != nil {
		return nil, err
	}
	upstreamReq.Header.Set("Authorization", "Bearer "+token)
	upstreamReq.Header.Set("Accept", "application/json")
	if account.IsGrokOAuth() && isGrokCLIProxyTarget(targetURL) {
		applyGrokCLIHeaders(upstreamReq.Header)
	}
	if endpoint.RequiresRequestBody() {
		contentType = strings.TrimSpace(contentType)
		if contentType == "" {
			contentType = "application/json"
		}
		upstreamReq.Header.Set("Content-Type", contentType)
	}
	// 账号级请求头覆写最后应用，配置值优先于内置默认头。
	account.ApplyHeaderOverrides(upstreamReq.Context(), upstreamReq.Header)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	upstreamStart := time.Now()
	if owner, ok := grokVideoBindOwnerFrom(ctx); ok && owner.OnRequestStarted != nil {
		owner.OnRequestStarted()
	}
	upstreamReq = applySelfOperatedAccountOutboundGuard(upstreamReq, account)
	resp, err := s.httpUpstream.Do(upstreamReq, proxyURL, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if err != nil {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	defer func() { _ = resp.Body.Close() }()

	requestIDHeader := firstNonEmpty(resp.Header.Get("x-request-id"), resp.Header.Get("xai-request-id"))
	requestModel := requestInfo.Model
	if resp.StatusCode == http.StatusNotFound && endpoint == GrokMediaEndpointVideoStatus {
		altURL, altErr := buildGrokMediaURL(account, s.cfg, GrokMediaEndpointVideoGenerationsStatus, requestID)
		if altErr == nil && altURL != targetURL {
			_ = resp.Body.Close()
			altReq, altReqErr := http.NewRequestWithContext(upstreamCtx, http.MethodGet, altURL, nil)
			if altReqErr != nil {
				return nil, altReqErr
			}
			altReq.Header.Set("Authorization", "Bearer "+token)
			altReq.Header.Set("Accept", "application/json")
			if account.IsGrokOAuth() && isGrokCLIProxyTarget(altURL) {
				applyGrokCLIHeaders(altReq.Header)
			}
			account.ApplyHeaderOverrides(altReq.Context(), altReq.Header)
			altStart := time.Now()
			altReq = applySelfOperatedAccountOutboundGuard(altReq, account)
			altResp, altDoErr := s.httpUpstream.Do(altReq, proxyURL, account.ID, account.Concurrency)
			SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds()+time.Since(altStart).Milliseconds())
			if altDoErr != nil {
				return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, altDoErr, false)
			}
			resp = altResp
			endpoint = GrokMediaEndpointVideoGenerationsStatus
			requestIDHeader = firstNonEmpty(resp.Header.Get("x-request-id"), resp.Header.Get("xai-request-id"), requestIDHeader)
		}
	}
	if resp.StatusCode >= 400 {
		if owner, ok := grokVideoBindOwnerFrom(ctx); ok && owner.OnRejected != nil {
			if err := owner.OnRejected(ctx); err != nil {
				return nil, ErrBillingServiceUnavailable.WithCause(err)
			}
		}
		return s.handleGrokMediaErrorResponse(ctx, resp, c, account, requestIDHeader, requestModel)
	}

	s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, requestModel), account, resp.Header, resp.StatusCode)
	respBody, err := ReadUpstreamResponseBody(resp.Body, s.cfg, c, openAITooLargeError)
	if err != nil {
		return nil, err
	}
	if endpoint == GrokMediaEndpointImagesGenerations || endpoint == GrokMediaEndpointImagesEdits {
		if countOpenAIResponseImageOutputsFromJSONBytes(respBody) <= 0 {
			setOpsUpstreamError(c, http.StatusBadGateway, "xAI upstream returned no image output", truncateString(string(respBody), 512))
			return nil, &UpstreamFailoverError{
				StatusCode:      http.StatusBadGateway,
				ResponseBody:    respBody,
				ResponseHeaders: resp.Header.Clone(),
			}
		}
	}
	if endpoint == GrokMediaEndpointVideoStatus || endpoint == GrokMediaEndpointVideoGenerationsStatus {
		respBody = rewriteGrokMediaVideoContentURLs(
			respBody,
			requestID,
			grokMediaContentProxyURL(c, requestID),
		)
	}
	usage := grokMediaUsageFromResponse(endpoint, requestInfo, respBody)
	if bindID := strings.TrimSpace(usage.ResponseID); bindID != "" &&
		(endpoint == GrokMediaEndpointVideosGenerations || endpoint == GrokMediaEndpointVideosEdits || endpoint == GrokMediaEndpointVideosExtensions) {
		if owner, ok := grokVideoBindOwnerFrom(ctx); ok {
			ttl := grokVideoPendingBillingTTL(s.cfg)
			rememberGrokVideoAccount(derefGroupID(owner.GroupID), owner.UserID, owner.APIKeyID, bindID, account, ttl)
			// Memory bind already recorded; redis miss must not delay the create response.
			_ = s.BindGrokMediaVideoRequestAccount(ctx, owner.GroupID, bindID, owner.UserID, owner.APIKeyID, account.ID)
			if owner.PendingBilling != nil {
				pending := *owner.PendingBilling
				pending.BillingModel = requestModel
				pending.UpstreamModel = upstreamModel
				pending.VideoResolution = usage.VideoResolution
				pending.VideoDurationSeconds = usage.VideoDurationSeconds
				// Publish billing identity before the task ID reaches the client.
				// The accepted job survives client cancellation and cross-host polling.
				storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				if owner.OnAccepted != nil {
					if err := owner.OnAccepted(storeCtx, bindID, pending); err != nil {
						cancel()
						return nil, ErrBillingServiceUnavailable.WithCause(err)
					}
				}
				storeErr := s.StoreGrokVideoPendingBilling(storeCtx, bindID, owner.UserID, owner.APIKeyID, pending)
				if storeErr != nil {
					storeErr = s.StoreGrokVideoPendingBilling(storeCtx, bindID, owner.UserID, owner.APIKeyID, pending)
				}
				cancel()
				if storeErr != nil {
					return nil, ErrBillingServiceUnavailable.WithCause(storeErr)
				}
			}
		}
	}
	respBody = adaptGrokVideoClientResponse(endpoint, requestID, respBody)
	resultModel := requestModel
	resultBillingModel := requestModel
	if endpoint == GrokMediaEndpointVideoStatus || endpoint == GrokMediaEndpointVideoGenerationsStatus {
		// Status has no request body model; use upstream status fields when billable.
		if m := strings.TrimSpace(usage.Model); m != "" {
			resultModel = m
		}
		if m := strings.TrimSpace(usage.BillingModel); m != "" {
			resultBillingModel = m
		}
	}
	result := &OpenAIForwardResult{
		RequestID:            requestIDHeader,
		UpstreamHeaders:      resp.Header,
		ResponseID:           usage.ResponseID,
		Usage:                usage.Usage,
		Model:                resultModel,
		BillingModel:         resultBillingModel,
		UpstreamModel:        upstreamModel,
		ResponseHeaders:      resp.Header.Clone(),
		Duration:             time.Since(startTime),
		ImageCount:           usage.ImageCount,
		ImageSize:            usage.ImageSize,
		ImageInputSize:       usage.ImageInputSize,
		ImageOutputSizes:     usage.ImageOutputSizes,
		VideoCount:           usage.VideoCount,
		VideoResolution:      usage.VideoResolution,
		VideoDurationSeconds: usage.VideoDurationSeconds,
		VideoInputSeconds:    clonePricingFloat64(usage.VideoInputSeconds),
	}
	if endpoint == GrokMediaEndpointVideoStatus || endpoint == GrokMediaEndpointVideoGenerationsStatus {
		result.VideoStatus = strings.ToLower(strings.TrimSpace(gjson.GetBytes(respBody, "status").String()))
	}
	if err := runGrokMediaBeforePublish(ctx, result); err != nil {
		return nil, err
	}
	writeGrokMediaResponse(c, resp, respBody, s.responseHeaderFilter)
	return result, nil
}

func (s *OpenAIGatewayService) forwardGrokMediaVideoContent(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	token, requestID string,
	startTime time.Time,
	contentLookupEndpoint GrokMediaEndpoint,
) (*OpenAIForwardResult, error) {
	statusEndpoint := GrokMediaEndpointVideoStatus
	if contentLookupEndpoint == GrokMediaEndpointVideoGenerationsContent {
		statusEndpoint = GrokMediaEndpointVideoGenerationsStatus
	}
	statusURL, err := buildGrokMediaURL(account, s.cfg, statusEndpoint, requestID)
	if err != nil {
		return nil, err
	}

	upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
	defer releaseUpstreamCtx()
	statusReq, err := http.NewRequestWithContext(
		WithHTTPUpstreamRedirectsDisabled(upstreamCtx),
		http.MethodGet,
		statusURL,
		nil,
	)
	if err != nil {
		return nil, err
	}
	statusReq.Header.Set("Authorization", "Bearer "+token)
	statusReq.Header.Set("Accept", "application/json")
	if account.IsGrokOAuth() && isGrokCLIProxyTarget(statusURL) {
		applyGrokCLIHeaders(statusReq.Header)
	}
	account.ApplyHeaderOverrides(statusReq.Context(), statusReq.Header)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	upstreamStart := time.Now()
	statusReq = applySelfOperatedAccountOutboundGuard(statusReq, account)
	statusResp, err := s.httpUpstream.Do(statusReq, proxyURL, account.ID, account.Concurrency)
	if err != nil {
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	statusRequestID := firstNonEmpty(statusResp.Header.Get("x-request-id"), statusResp.Header.Get("xai-request-id"))
	if statusResp.StatusCode == http.StatusNotFound {
		altURL, altErr := buildGrokMediaURL(account, s.cfg, GrokMediaEndpointVideoGenerationsStatus, requestID)
		if altErr == nil && altURL != statusURL {
			_ = statusResp.Body.Close()
			altReq, altReqErr := http.NewRequestWithContext(
				WithHTTPUpstreamRedirectsDisabled(upstreamCtx),
				http.MethodGet,
				altURL,
				nil,
			)
			if altReqErr != nil {
				SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
				return nil, altReqErr
			}
			altReq.Header.Set("Authorization", "Bearer "+token)
			altReq.Header.Set("Accept", "application/json")
			if account.IsGrokOAuth() && isGrokCLIProxyTarget(altURL) {
				applyGrokCLIHeaders(altReq.Header)
			}
			account.ApplyHeaderOverrides(altReq.Context(), altReq.Header)
			altReq = applySelfOperatedAccountOutboundGuard(altReq, account)
			altResp, altDoErr := s.httpUpstream.Do(altReq, proxyURL, account.ID, account.Concurrency)
			if altDoErr != nil {
				SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
				return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, altDoErr, false)
			}
			statusResp = altResp
			statusEndpoint = GrokMediaEndpointVideoGenerationsStatus
			statusRequestID = firstNonEmpty(statusResp.Header.Get("x-request-id"), statusResp.Header.Get("xai-request-id"), statusRequestID)
		}
	}
	if statusResp.StatusCode >= 300 {
		defer func() { _ = statusResp.Body.Close() }()
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		if statusResp.StatusCode < 400 {
			return nil, fmt.Errorf("grok media status redirect is not allowed")
		}
		return s.handleGrokMediaErrorResponse(ctx, statusResp, c, account, statusRequestID, "")
	}
	statusBody, err := ReadUpstreamResponseBody(statusResp.Body, s.cfg, c, openAITooLargeError)
	_ = statusResp.Body.Close()
	if err != nil {
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		return nil, err
	}

	contentURL, err := grokMediaSignedVideoContentURL(statusBody, requestID)
	if err != nil {
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		return nil, err
	}
	signedContent := contentURL != ""
	if !signedContent {
		contentEndpoint := GrokMediaEndpointVideoContent
		if statusEndpoint == GrokMediaEndpointVideoGenerationsStatus {
			contentEndpoint = GrokMediaEndpointVideoGenerationsContent
		}
		contentURL, err = buildGrokMediaURL(account, s.cfg, contentEndpoint, requestID)
		if err != nil {
			SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
			return nil, err
		}
	}

	// Upstream content endpoints are allowed to answer with a redirect to their
	// own CDN (第三方中转普遍用 302 跳 CDN). Follow it, but validate every hop's
	// resolved address so a relay cannot point this credential-bearing request
	// at a private/loopback target.
	// ponytail: follows up to 10 hops like the shared redirectChecker; raise only
	// if a real provider chains further.
	contentCtx := WithHTTPUpstreamRedirectsAllowed(WithHTTPUpstreamPublicHostsOnly(upstreamCtx))
	contentCtx = WithSelfOperatedAccountOutboundGuard(contentCtx, account)
	contentReq, err := http.NewRequestWithContext(
		contentCtx,
		http.MethodGet,
		contentURL,
		nil,
	)
	if err != nil {
		SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
		return nil, err
	}
	contentReq.Header.Set("Accept", "*/*")
	if c != nil {
		if rangeHeader := strings.TrimSpace(c.GetHeader("Range")); rangeHeader != "" {
			contentReq.Header.Set("Range", rangeHeader)
		}
	}
	if !signedContent {
		contentReq.Header.Set("Authorization", "Bearer "+token)
		if account.IsGrokOAuth() && isGrokCLIProxyTarget(contentURL) {
			applyGrokCLIHeaders(contentReq.Header)
		}
		account.ApplyHeaderOverrides(contentReq.Context(), contentReq.Header)
	}

	contentResp, err := s.httpUpstream.Do(contentReq, proxyURL, account.ID, account.Concurrency)
	SetOpsLatencyMs(c, OpsUpstreamLatencyMsKey, time.Since(upstreamStart).Milliseconds())
	if err != nil {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, false)
	}
	defer func() { _ = contentResp.Body.Close() }()
	contentRequestID := firstNonEmpty(contentResp.Header.Get("x-request-id"), contentResp.Header.Get("xai-request-id"), statusRequestID)
	// A 3xx still visible here means the redirect was refused or the chain ended
	// without reaching content; surface it as an upstream error instead of a
	// generic failure so the cause is diagnosable.
	if contentResp.StatusCode >= 300 && contentResp.StatusCode < 400 {
		return nil, fmt.Errorf("grok media content redirect was not followed (status %d)", contentResp.StatusCode)
	}
	if contentResp.StatusCode >= 400 && contentResp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		return s.handleGrokMediaErrorResponse(ctx, contentResp, c, account, contentRequestID, "")
	}

	s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, ""), account, contentResp.Header, contentResp.StatusCode)
	// Content download is an alternate completion observation: when status body is
	// official done+video.url, attach billable units so the handler can claim once
	// (same path as status polling). Pending snapshot is merged in the handler.
	result := &OpenAIForwardResult{
		RequestID:       contentRequestID,
		UpstreamHeaders: contentResp.Header,
		ResponseHeaders: contentResp.Header.Clone(),
		Duration:        time.Since(startTime),
	}
	if billed := ExtractGrokVideoBillingFromStatusBody(statusBody, nil, requestID); billed != nil {
		result.ResponseID = firstNonEmpty(billed.ResponseID, strings.TrimSpace(requestID))
		result.Model = billed.Model
		result.BillingModel = billed.BillingModel
		result.UpstreamModel = billed.UpstreamModel
		result.VideoCount = billed.VideoCount
		result.VideoResolution = billed.VideoResolution
		result.VideoDurationSeconds = billed.VideoDurationSeconds
		result.VideoInputSeconds = clonePricingFloat64(billed.VideoInputSeconds)
		result.VideoStatus = strings.ToLower(strings.TrimSpace(gjson.GetBytes(statusBody, "status").String()))
	}
	if err := runGrokMediaBeforePublish(ctx, result); err != nil {
		return nil, err
	}
	if err := writeGrokMediaContentResponse(c, contentResp); err != nil {
		return nil, err
	}
	return result, nil
}

func grokMediaSignedVideoContentURL(body []byte, requestID string) (string, error) {
	rawURL := strings.TrimSpace(gjson.GetBytes(body, "video.url").String())
	if rawURL == "" {
		return "", nil
	}
	// An upstream Sub2API rewrites protected content URLs to its own proxy
	// endpoint. Treat that as an authenticated relay path, not as a signed URL;
	// the caller will rebuild it against the configured account base URL and
	// attach the upstream API key.
	if isGrokMediaVideoContentURL(rawURL, requestID) {
		return "", nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("grok media status returned an invalid video content URL: %w", err)
	}
	if strings.EqualFold(parsed.Scheme, "https") &&
		strings.EqualFold(parsed.Hostname(), "vidgen.x.ai") &&
		(parsed.Port() == "" || parsed.Port() == "443") &&
		parsed.User == nil {
		return parsed.String(), nil
	}
	// Relays also answer with their own public CDN links (e.g. cdn.<relay>),
	// which are neither the official signed URL nor the relay's content
	// endpoint. An upstream-supplied URL is never fetched here: fall back to the
	// authenticated content endpoint instead of failing the whole download.
	return "", nil
}

func isGrokCLIProxyTarget(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	return err == nil && strings.EqualFold(parsed.Hostname(), "cli-chat-proxy.grok.com")
}

func prepareGrokMediaForwardBody(endpoint GrokMediaEndpoint, body []byte, contentType string) ([]byte, string, error) {
	switch endpoint {
	case GrokMediaEndpointVideosGenerations, GrokMediaEndpointVideosEdits, GrokMediaEndpointVideosExtensions:
		return prepareGrokVideoForwardBody(body, contentType)
	case GrokMediaEndpointImagesEdits:
		// continue below
	default:
		return body, contentType, nil
	}
	if validJSON(body) {
		out, err := normalizeGrokMediaJSONImageRefs(body)
		return out, contentType, err
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		return body, contentType, nil
	}

	info := ParseGrokMediaRequest(contentType, body)
	if info.ParseErr != nil {
		return nil, "", info.ParseErr
	}
	payload := make(map[string]any)
	if info.Model != "" {
		payload["model"] = info.Model
	}
	if info.Prompt != "" {
		payload["prompt"] = info.Prompt
	}
	if info.N > 1 {
		payload["n"] = info.N
	}
	if info.Size != "" {
		payload["size"] = info.Size
	}
	if info.ImageResolution != "" {
		payload["resolution"] = info.ImageResolution
	}
	if info.Quality != "" {
		payload["quality"] = info.Quality
	}
	if info.AspectRatio != "" {
		payload["aspect_ratio"] = info.AspectRatio
	}

	images, err := info.orderedImageObjects()
	if err != nil {
		return nil, "", err
	}
	if len(images) > grokMediaMaxEditSourceImages {
		return nil, "", fmt.Errorf("a maximum of %d source images is supported for image edits", grokMediaMaxEditSourceImages)
	}
	if len(images) > 0 {
		payload["image"] = images[0]
		if len(images) > 1 {
			payload["images"] = images
		}
	}

	maskImageURL := strings.TrimSpace(info.MaskImageURL)
	if info.MaskUpload != nil {
		dataURL, err := openAIImageUploadToDataURL(*info.MaskUpload)
		if err != nil {
			return nil, "", err
		}
		maskImageURL = dataURL
	}
	if maskImageURL != "" {
		payload["mask"] = grokMediaImageObject(maskImageURL)
	}

	out, err := marshalOpenAIUpstreamJSON(payload)
	if err != nil {
		return nil, "", err
	}
	return out, "application/json", nil
}

func prepareGrokVideoForwardBody(body []byte, contentType string) ([]byte, string, error) {
	if validJSON(body) {
		return body, "application/json", nil
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		if strings.TrimSpace(contentType) == "" {
			return body, "application/json", nil
		}
		return body, contentType, nil
	}

	info := GrokMediaRequestInfo{}
	parseGrokMediaMultipartRequest(contentType, body, &info)
	if info.ParseErr != nil {
		return nil, "", info.ParseErr
	}
	payload := make(map[string]any)
	if model := strings.TrimSpace(info.Model); model != "" {
		payload["model"] = model
	}
	if prompt := strings.TrimSpace(info.Prompt); prompt != "" {
		payload["prompt"] = prompt
	}
	if info.DurationSeconds > 0 {
		payload["duration"] = info.DurationSeconds
	}
	if aspectRatio := strings.TrimSpace(info.AspectRatio); aspectRatio != "" {
		payload["aspect_ratio"] = aspectRatio
	} else if derived := grokImagineAspectRatioFromSize(info.Size); derived != "" {
		payload["aspect_ratio"] = derived
	}
	if resolution := strings.TrimSpace(info.Resolution); resolution != "" {
		payload["resolution"] = resolution
	}

	images, err := info.orderedImageObjects()
	if err != nil {
		return nil, "", err
	}
	if len(images) == 1 {
		payload["image"] = images[0]
	} else if len(images) > 1 {
		payload["image"] = images[0]
		payload["reference_images"] = images[1:]
	}

	out, err := marshalOpenAIUpstreamJSON(payload)
	if err != nil {
		return nil, "", err
	}
	return out, "application/json", nil
}

func parseGrokMediaDurationValue(value gjson.Result) int {
	if !value.Exists() {
		return 0
	}
	switch value.Type {
	case gjson.Number:
		return int(value.Int())
	case gjson.String:
		duration, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil {
			return 0
		}
		return duration
	default:
		return 0
	}
}

func canonicalizeGrokMediaDurationField(body []byte) ([]byte, error) {
	duration := gjson.GetBytes(body, "duration")
	seconds := gjson.GetBytes(body, "seconds")
	if duration.Exists() {
		if !seconds.Exists() {
			return body, nil
		}
		out, err := sjson.DeleteBytes(body, "seconds")
		if err != nil {
			return nil, fmt.Errorf("remove grok media seconds alias: %w", err)
		}
		return out, nil
	}
	if parsed := parseGrokMediaDurationValue(seconds); parsed > 0 {
		out, err := sjson.SetBytes(body, "duration", parsed)
		if err != nil {
			return nil, fmt.Errorf("rewrite grok media duration: %w", err)
		}
		out, err = sjson.DeleteBytes(out, "seconds")
		if err != nil {
			return nil, fmt.Errorf("remove grok media seconds alias: %w", err)
		}
		return out, nil
	}
	return body, nil
}

func normalizeGrokMediaJSONImageRefs(body []byte) ([]byte, error) {
	info := ParseGrokMediaRequest("application/json", body)
	if len(info.InputImageURLs) > grokMediaMaxEditSourceImages {
		return nil, fmt.Errorf("a maximum of %d source images is supported for image edits", grokMediaMaxEditSourceImages)
	}
	out := body
	var err error
	for _, field := range []string{"image", "images", "reference_images", "mask"} {
		out, err = rewriteGrokMediaJSONImageField(out, field)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func rewriteGrokMediaJSONImageField(body []byte, path string) ([]byte, error) {
	value := gjson.GetBytes(body, path)
	if !value.Exists() {
		return body, nil
	}
	if value.IsArray() {
		rewritten := make([]map[string]string, 0, len(value.Array()))
		for _, item := range value.Array() {
			imageURL := extractGrokMediaImageURL(item)
			if imageURL == "" {
				return body, nil
			}
			rewritten = append(rewritten, grokMediaImageObject(imageURL))
		}
		out, err := sjson.SetBytes(body, path, rewritten)
		if err != nil {
			return nil, fmt.Errorf("rewrite grok media %s: %w", path, err)
		}
		return out, nil
	}
	imageURL := extractGrokMediaImageURL(value)
	if imageURL == "" {
		return body, nil
	}
	out, err := sjson.SetBytes(body, path, grokMediaImageObject(imageURL))
	if err != nil {
		return nil, fmt.Errorf("rewrite grok media %s: %w", path, err)
	}
	return out, nil
}

func normalizeGrokMediaForwardBody(endpoint GrokMediaEndpoint, body []byte, contentType string) ([]byte, string, error) {
	if !endpoint.RequiresRequestBody() || !validJSON(body) {
		return body, contentType, nil
	}
	var imageFields []string
	switch endpoint {
	case GrokMediaEndpointImagesEdits:
		imageFields = []string{"image", "images", "reference_images", "mask"}
	case GrokMediaEndpointVideosGenerations:
		imageFields = []string{"image", "images", "reference_images", "first_frame", "last_frame"}
	}
	var err error
	if endpoint == GrokMediaEndpointVideosGenerations || endpoint == GrokMediaEndpointVideosEdits || endpoint == GrokMediaEndpointVideosExtensions {
		body, err = canonicalizeGrokMediaDurationField(body)
		if err != nil {
			return nil, "", err
		}
		contentType = "application/json"
	}
	body, err = canonicalizeGrokMediaImageURLFields(body, imageFields...)
	if err != nil {
		return nil, "", err
	}
	info := ParseGrokMediaRequest(contentType, body)
	if info.ParseErr != nil {
		return nil, "", info.ParseErr
	}
	upstreamModel := NormalizeGrokMediaModelForEndpoint(endpoint, info.Model, info.HasInputImage())
	if upstreamModel == "" || upstreamModel == info.Model {
		return body, contentType, nil
	}
	out, err := sjson.SetBytes(body, "model", upstreamModel)
	if err != nil {
		return nil, "", fmt.Errorf("rewrite grok media model: %w", err)
	}
	return out, contentType, nil
}

func canonicalizeGrokMediaImageURLFields(body []byte, fields ...string) ([]byte, error) {
	out := body
	for _, field := range fields {
		value := gjson.GetBytes(out, field)
		if !value.Exists() {
			continue
		}
		if value.IsArray() {
			for index := range value.Array() {
				var err error
				out, err = canonicalizeGrokMediaImageURLObject(out, fmt.Sprintf("%s.%d", field, index))
				if err != nil {
					return nil, err
				}
			}
			continue
		}
		var err error
		out, err = canonicalizeGrokMediaImageURLObject(out, field)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func canonicalizeGrokMediaImageURLObject(body []byte, path string) ([]byte, error) {
	legacyPath := path + ".image_url"
	legacy := gjson.GetBytes(body, legacyPath)
	if !legacy.Exists() {
		return body, nil
	}

	out := body
	if strings.TrimSpace(gjson.GetBytes(out, path+".url").String()) == "" {
		var err error
		out, err = sjson.SetBytes(out, path+".url", legacy.Value())
		if err != nil {
			return nil, fmt.Errorf("normalize grok media image url: %w", err)
		}
	}
	out, err := sjson.DeleteBytes(out, legacyPath)
	if err != nil {
		return nil, fmt.Errorf("remove legacy grok media image url: %w", err)
	}
	return out, nil
}

func sanitizeGrokMediaForwardBody(endpoint GrokMediaEndpoint, body []byte, contentType string) ([]byte, string, error) {
	if !endpoint.RequiresRequestBody() || !validJSON(body) {
		return body, contentType, nil
	}
	switch endpoint {
	case GrokMediaEndpointImagesGenerations, GrokMediaEndpointImagesEdits:
		out, err := applyGrokImagineImageGeometry(body)
		if err != nil {
			return nil, "", fmt.Errorf("sanitize grok media size: %w", err)
		}
		return out, contentType, nil
	case GrokMediaEndpointVideosGenerations, GrokMediaEndpointVideosEdits, GrokMediaEndpointVideosExtensions:
		out, err := applyGrokImagineVideoGeometry(body)
		if err != nil {
			return nil, "", fmt.Errorf("sanitize grok media video geometry: %w", err)
		}
		return out, contentType, nil
	default:
		return body, contentType, nil
	}
}

func (r GrokMediaRequestInfo) HasInputImage() bool {
	return len(r.InputImageURLs) > 0 || len(r.Uploads) > 0
}

// NormalizeGrokMediaModelForEndpoint resolves the built-in upstream model alias
// for a media endpoint before account-level model mapping and scheduling.
func NormalizeGrokMediaModelForEndpoint(endpoint GrokMediaEndpoint, model string, hasInputImage bool) string {
	model = strings.TrimSpace(model)
	switch endpoint {
	case GrokMediaEndpointImagesGenerations, GrokMediaEndpointImagesEdits:
		if model == "grok-imagine" {
			return "grok-imagine-image-quality"
		}
	case GrokMediaEndpointVideosGenerations:
		// xAI's 1.5 model is image-to-video only. Keep the requested model
		// unchanged when the image is missing so the upstream returns its
		// documented invalid-argument response instead of silently switching
		// models and pricing.
		_ = hasInputImage
	}
	return model
}

type grokMediaUsageMetadata struct {
	ResponseID           string
	Usage                OpenAIUsage
	Model                string
	BillingModel         string
	ImageCount           int
	ImageSize            string
	ImageInputSize       string
	ImageOutputSizes     []string
	VideoCount           int
	VideoResolution      string
	VideoDurationSeconds int
	VideoInputSeconds    *float64
}

func grokMediaUsageFromResponse(endpoint GrokMediaEndpoint, requestInfo GrokMediaRequestInfo, responseBody []byte) grokMediaUsageMetadata {
	usage, _ := extractOpenAIUsageFromJSONBytes(responseBody)
	meta := grokMediaUsageMetadata{Usage: usage}
	switch endpoint {
	case GrokMediaEndpointImagesGenerations, GrokMediaEndpointImagesEdits:
		meta.ImageCount = countOpenAIResponseImageOutputsFromJSONBytes(responseBody)
		meta.ImageSize = requestInfo.SizeTier
		meta.ImageInputSize = requestInfo.Size
		meta.ImageOutputSizes = collectOpenAIResponseImageOutputSizesFromJSONBytes(responseBody)
	case GrokMediaEndpointVideosGenerations, GrokMediaEndpointVideosEdits, GrokMediaEndpointVideosExtensions:
		// Async video: capture request_id + create-time pricing params only.
		// Billable VideoCount is set later when status polling observes video.url.
		meta.ResponseID = extractGrokMediaVideoRequestID(responseBody)
		meta.VideoResolution = requestInfo.Resolution
		meta.VideoDurationSeconds = requestInfo.DurationSeconds
	case GrokMediaEndpointVideoStatus, GrokMediaEndpointVideoGenerationsStatus:
		// Prefer status-body URL success + upstream duration/resolution when present.
		if IsGrokVideoStatusBillable(responseBody) {
			// provisional units; handler merges with pending snapshot before RecordUsage.
			if billed := ExtractGrokVideoBillingFromStatusBody(responseBody, nil, ""); billed != nil {
				meta.ResponseID = billed.ResponseID
				meta.Model = billed.Model
				meta.BillingModel = billed.BillingModel
				meta.VideoCount = billed.VideoCount
				meta.VideoResolution = billed.VideoResolution
				meta.VideoDurationSeconds = billed.VideoDurationSeconds
				meta.VideoInputSeconds = clonePricingFloat64(billed.VideoInputSeconds)
			}
		}
	}
	return meta
}

func extractGrokMediaVideoRequestID(body []byte) string {
	if len(body) == 0 || !validJSON(body) {
		return ""
	}
	for _, path := range []string{"request_id", "id", "data.request_id", "data.id", "video.request_id", "video.id", "task_id", "data.task_id", "video.task_id"} {
		if id := strings.TrimSpace(gjson.GetBytes(body, path).String()); id != "" {
			return id
		}
	}
	return ""
}

func (s *OpenAIGatewayService) handleGrokMediaErrorResponse(
	ctx context.Context,
	resp *http.Response,
	c *gin.Context,
	account *Account,
	requestIDHeader string,
	requestedModel string,
) (*OpenAIForwardResult, error) {
	body := s.readUpstreamErrorBody(resp)
	defer GuardUpstreamFinancialError(c, resp.StatusCode, body)()
	// Reconcile readiness before configurable passthrough branches can return;
	// otherwise a Grok 429 can remain schedulable.
	s.handleGrokAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, body)
	upstreamMsg := sanitizeUpstreamErrorMessage(strings.TrimSpace(extractUpstreamErrorMessage(body)))
	if upstreamMsg == "" {
		upstreamMsg = fmt.Sprintf("xAI upstream returned status %d", resp.StatusCode)
	}

	upstreamDetail := ""
	if s.cfg != nil && s.cfg.Gateway.LogUpstreamErrorBody {
		maxBytes := s.cfg.Gateway.LogUpstreamErrorBodyMaxBytes
		if maxBytes <= 0 {
			maxBytes = 2048
		}
		upstreamDetail = truncateString(string(body), maxBytes)
	}
	setOpsUpstreamError(c, resp.StatusCode, upstreamMsg, upstreamDetail)
	if isGrokContentPolicyRejection(resp.StatusCode, body) {
		clientMsg := grokContentPolicyClientMessage(body)
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  requestIDHeader,
			Kind:               "http_error",
			Message:            clientMsg,
			Detail:             upstreamDetail,
		})
		MarkResponseCommitted(c)
		writeGrokMediaErrorResponse(c, http.StatusForbidden, "invalid_request_error", clientMsg)
		return nil, fmt.Errorf("grok content policy rejection: %s", clientMsg)
	}

	if status, errType, errMsg, matched := applyErrorPassthroughRule(
		c,
		account.Platform,
		resp.StatusCode,
		body,
		http.StatusBadGateway,
		"upstream_error",
		"Upstream request failed",
	); matched {
		MarkResponseCommitted(c)
		writeGrokMediaErrorResponse(c, status, errType, errMsg)
		return nil, fmt.Errorf("upstream error: %d (passthrough rule matched) message=%s", resp.StatusCode, upstreamMsg)
	}

	if !account.ShouldHandleErrorCode(resp.StatusCode) {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			AccountName:        account.Name,
			UpstreamStatusCode: resp.StatusCode,
			UpstreamRequestID:  requestIDHeader,
			Kind:               "http_error",
			Message:            upstreamMsg,
			Detail:             upstreamDetail,
		})
		MarkResponseCommitted(c)
		writeGrokMediaErrorResponse(c, http.StatusInternalServerError, "upstream_error", "Upstream gateway error")
		return nil, fmt.Errorf("upstream error: %d (not in custom error codes) message=%s", resp.StatusCode, upstreamMsg)
	}

	kind := "http_error"
	qualityMismatch := isGrokImageQualityUnsupported(resp.StatusCode, requestedModel, body)
	if qualityMismatch || s.shouldFailoverGrokUpstreamError(resp.StatusCode, body) {
		kind = "failover"
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		ProxyID:            opsUpstreamProxyID(account),
		ProxyName:          opsUpstreamProxyName(account),
		Platform:           account.Platform,
		AccountID:          account.ID,
		AccountName:        account.Name,
		UpstreamStatusCode: resp.StatusCode,
		UpstreamRequestID:  requestIDHeader,
		Kind:               kind,
		Message:            upstreamMsg,
		Detail:             upstreamDetail,
	})
	if kind == "failover" {
		if qualityMismatch {
			return nil, &UpstreamFailoverError{
				StatusCode:        resp.StatusCode,
				ResponseBody:      body,
				ResponseHeaders:   resp.Header.Clone(),
				Reason:            GrokImageQualityUnsupportedReason,
				NextAccountAction: NextAccountRetry,
				ClientStatusCode:  http.StatusBadRequest,
				ClientMessage:     upstreamMsg,
			}
		}
		retryable, retryDelay, retryDeadline, retryMax := grokSameAccountRetryMetadata(account, resp.StatusCode, body)
		return nil, &UpstreamFailoverError{
			StatusCode:               resp.StatusCode,
			ResponseBody:             body,
			ResponseHeaders:          resp.Header.Clone(),
			RetryableOnSameAccount:   retryable,
			RequestScopedTransient:   retryable && resp.StatusCode == http.StatusTooManyRequests,
			SameAccountRetryDelay:    retryDelay,
			SameAccountRetryDeadline: retryDeadline,
			SameAccountRetryMax:      retryMax,
		}
	}

	MarkResponseCommitted(c)
	writeGrokMediaErrorResponse(c, resp.StatusCode, grokMediaErrorType(resp.StatusCode), upstreamMsg)
	return nil, fmt.Errorf("upstream error: %d %s", resp.StatusCode, upstreamMsg)
}

func grokMediaErrorType(statusCode int) string {
	switch statusCode {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	default:
		return "upstream_error"
	}
}

func writeGrokMediaErrorResponse(c *gin.Context, statusCode int, errType, message string) {
	if c == nil || c.Writer == nil || c.Writer.Written() {
		return
	}
	c.JSON(statusCode, gin.H{
		"error": gin.H{
			"type":    strings.TrimSpace(errType),
			"message": ClientUpstreamErrorMessage(strings.TrimSpace(message)),
		},
	})
}

func grokVideoClientResponseEndpoint(endpoint GrokMediaEndpoint) bool {
	switch endpoint {
	case GrokMediaEndpointVideosGenerations, GrokMediaEndpointVideosEdits, GrokMediaEndpointVideosExtensions,
		GrokMediaEndpointVideoStatus, GrokMediaEndpointVideoGenerationsStatus:
		return true
	default:
		return false
	}
}

func adaptGrokVideoClientResponse(endpoint GrokMediaEndpoint, requestID string, body []byte) []byte {
	if !grokVideoClientResponseEndpoint(endpoint) || len(body) == 0 || !validJSON(body) {
		return body
	}
	out := body
	taskID := extractGrokMediaVideoRequestID(out)
	if taskID == "" {
		taskID = strings.TrimSpace(requestID)
	}
	if taskID != "" {
		if strings.TrimSpace(gjson.GetBytes(out, "id").String()) == "" {
			if next, err := sjson.SetBytes(out, "id", taskID); err == nil {
				out = next
			}
		}
		if strings.TrimSpace(gjson.GetBytes(out, "request_id").String()) == "" {
			if next, err := sjson.SetBytes(out, "request_id", taskID); err == nil {
				out = next
			}
		}
	}
	if endpoint != GrokMediaEndpointVideoStatus && endpoint != GrokMediaEndpointVideoGenerationsStatus {
		return out
	}
	switch strings.ToLower(strings.TrimSpace(gjson.GetBytes(out, "status").String())) {
	case "done":
		if next, err := sjson.SetBytes(out, "status", "completed"); err == nil {
			out = next
		}
	case "expired":
		if next, err := sjson.SetBytes(out, "status", "failed"); err == nil {
			out = next
		}
	}
	return out
}

func writeGrokMediaResponse(c *gin.Context, resp *http.Response, body []byte, filter *responseheaders.CompiledHeaderFilter) {
	if c == nil || resp == nil {
		return
	}
	if upstreamFinancialFailureEnvelope(body) && WriteUpstreamFinancialError(c, 0, body) {
		return
	}
	writeOpenAIPassthroughResponseHeaders(c.Writer.Header(), resp.Header, filter)
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
	}
	c.Data(resp.StatusCode, contentType, body)
}

func safeGrokMediaContentType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(trimmed, ";")[0]))
	switch {
	case strings.HasPrefix(mediaType, "video/"):
		return mediaType
	case strings.HasPrefix(mediaType, "audio/"):
		return mediaType
	case mediaType == "image/png" || mediaType == "image/jpeg" || mediaType == "image/webp" || mediaType == "image/gif":
		return mediaType
	default:
		return "application/octet-stream"
	}
}

func writeGrokMediaContentResponse(c *gin.Context, resp *http.Response) error {
	if c == nil || resp == nil || resp.Body == nil {
		return fmt.Errorf("grok media content response is incomplete")
	}

	for _, name := range []string{
		"Content-Length",
		"Content-Range",
		"Accept-Ranges",
	} {
		if value := strings.TrimSpace(resp.Header.Get(name)); value != "" {
			c.Header(name, value)
		}
	}
	if strings.TrimSpace(c.Writer.Header().Get("Content-Length")) == "" && resp.ContentLength >= 0 {
		c.Header("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	c.Header("Content-Type", safeGrokMediaContentType(resp.Header.Get("Content-Type")))
	if strings.TrimSpace(resp.Header.Get("Content-Disposition")) == "" {
		c.Header("Content-Disposition", "attachment")
	} else {
		c.Header("Content-Disposition", strings.TrimSpace(resp.Header.Get("Content-Disposition")))
	}
	c.Status(resp.StatusCode)
	MarkResponseCommitted(c)
	_, err := io.Copy(c.Writer, resp.Body)
	return err
}

func rewriteGrokMediaVideoContentURLs(body []byte, requestID, proxyURL string) []byte {
	if len(body) == 0 || strings.TrimSpace(requestID) == "" || strings.TrimSpace(proxyURL) == "" || !validJSON(body) {
		return body
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return body
	}
	changed := rewriteGrokMediaKnownVideoURL(&value, proxyURL)
	if rewriteGrokMediaVideoContentURLValue(&value, requestID, proxyURL) {
		changed = true
	}
	if !changed {
		return body
	}
	rewritten, err := json.Marshal(value)
	if err != nil {
		return body
	}
	return rewritten
}

func rewriteGrokMediaKnownVideoURL(value *any, proxyURL string) bool {
	if value == nil {
		return false
	}
	root, ok := (*value).(map[string]any)
	if !ok {
		return false
	}
	changed := rewriteGrokMediaStringURLField(root, "url", proxyURL)
	changed = rewriteGrokMediaStringURLField(root, "download_url", proxyURL) || changed
	changed = rewriteGrokMediaStringURLField(root, "video_url", proxyURL) || changed
	if video, ok := root["video"].(map[string]any); ok {
		changed = rewriteGrokMediaStringURLField(video, "url", proxyURL) || changed
		changed = rewriteGrokMediaStringURLField(video, "download_url", proxyURL) || changed
	}
	return changed
}

func rewriteGrokMediaStringURLField(obj map[string]any, key, proxyURL string) bool {
	rawURL, ok := obj[key].(string)
	if !ok || strings.TrimSpace(rawURL) == "" {
		return false
	}
	if !shouldHideGrokMediaUpstreamURL(rawURL) {
		return false
	}
	obj[key] = proxyURL
	return true
}

func shouldHideGrokMediaUpstreamURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "/") {
		return strings.Contains(trimmed, "/videos/")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return false
	}
	if host == "vidgen.x.ai" || strings.HasSuffix(host, ".vidgen.x.ai") {
		return false
	}
	if host == "x.ai" || strings.HasSuffix(host, ".x.ai") {
		return false
	}
	return true
}

func rewriteGrokMediaVideoContentURLValue(value *any, requestID, proxyURL string) bool {
	if value == nil {
		return false
	}
	switch typed := (*value).(type) {
	case map[string]any:
		changed := false
		for key, child := range typed {
			childValue := child
			if rewriteGrokMediaVideoContentURLValue(&childValue, requestID, proxyURL) {
				typed[key] = childValue
				changed = true
			}
		}
		return changed
	case []any:
		changed := false
		for index, child := range typed {
			childValue := child
			if rewriteGrokMediaVideoContentURLValue(&childValue, requestID, proxyURL) {
				typed[index] = childValue
				changed = true
			}
		}
		return changed
	case string:
		if isGrokMediaVideoContentURL(typed, requestID) && shouldHideGrokMediaUpstreamURL(typed) {
			*value = proxyURL
			return true
		}
	}
	return false
}

func isGrokMediaVideoContentURL(rawURL, requestID string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Path == "" {
		return false
	}
	segments := strings.Split(strings.Trim(parsed.EscapedPath(), "/"), "/")
	if len(segments) < 3 {
		return false
	}
	requestID = strings.Trim(requestID, "/")
	decodedID, err := url.PathUnescape(segments[len(segments)-2])
	if err != nil {
		return false
	}
	if segments[len(segments)-1] != "content" || decodedID != requestID {
		return false
	}
	if len(segments) >= 4 && segments[len(segments)-4] == "videos" && segments[len(segments)-3] == "generations" {
		return true
	}
	return segments[len(segments)-3] == "videos"
}

func grokMediaContentProxyURL(c *gin.Context, requestID string) string {
	if c == nil || c.Request == nil || c.Request.URL == nil || strings.TrimSpace(requestID) == "" {
		return ""
	}
	pathPrefix := ""
	if strings.HasPrefix(c.Request.URL.Path, "/v1/") {
		pathPrefix = "/v1"
	}
	return pathPrefix + "/videos/" + url.PathEscape(strings.Trim(requestID, "/")) + "/content"
}
