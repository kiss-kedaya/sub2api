package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type kimiMediaEndpoint string

const (
	kimiMediaEndpointChatCompletions kimiMediaEndpoint = "chat_completions"
	kimiMediaEndpointResponses       kimiMediaEndpoint = "responses"
	kimiMediaEndpointMessages        kimiMediaEndpoint = "messages"
)

type kimiMediaKind string

const (
	kimiMediaKindImage kimiMediaKind = "image"
	kimiMediaKindVideo kimiMediaKind = "video"
)

const (
	kimiMediaGlobalConcurrency     = 32
	kimiMediaImageTimeout          = 15 * time.Second
	kimiMediaVideoTimeout          = 30 * time.Second
	kimiMediaRequestDeadline       = 45 * time.Second
	kimiMediaResponseHeaderTimeout = 15 * time.Second
	kimiMediaMaxRedirects          = 5
	kimiMediaMaxUniqueURLs         = 8
	kimiMediaMaxRemoteSlots        = 16
	kimiMediaMaxImages             = 8
	kimiMediaMaxVideos             = 2
	kimiMediaMaxImageBytes         = 15 << 20  // 15 MiB
	kimiMediaMaxVideoBytes         = 30 << 20  // 30 MiB
	kimiMediaMaxTotalRawBytes      = 40 << 20  // 40 MiB
	kimiMediaDefaultMaxBodySize    = 256 << 20 // 256 MiB
	kimiMediaUserAgent             = "sub2api-media-fetch/1.0"
	kimiMediaInlineCacheGinKey     = "__sub2api_kimi_media_inline_cache"
)

// Fixed, sanitized client error messages — never echo resolved IPs, DNS errors,
// redirect targets, remote status text, or remote response bodies.
const (
	kimiMediaErrInvalidOrUnreachableURL           = "invalid or unreachable media URL: only public http(s) URLs are allowed"
	kimiMediaErrTimeout                           = "media URL download timed out"
	kimiMediaErrTooManyURLs                       = "too many remote media URLs in a single request (max 8 total, max 8 images, max 2 videos)"
	kimiMediaErrImageTooLarge                     = "remote image exceeds the 15 MiB size limit"
	kimiMediaErrVideoTooLarge                     = "remote video exceeds the 30 MiB size limit"
	kimiMediaErrTotalTooLarge                     = "combined remote media exceeds the 40 MiB per-request limit"
	kimiMediaErrBodyTooLarge                      = "request body exceeds maximum allowed size after inlining media"
	kimiMediaErrInvalidImageFormat                = "unsupported or invalid image format; only PNG, JPEG, WebP, and GIF images are supported"
	kimiMediaErrInvalidVideoFormat                = "unsupported or invalid video format; only MP4, MOV, WebM, MKV, AVI, OGG, and FLV videos are supported"
	kimiMediaErrResponsesVideoUnsupported         = "Kimi /v1/responses does not support video inputs; use /v1/chat/completions (video_url) or /v1/messages (video block) instead"
	kimiMediaErrUpstreamResponsesVideoUnsupported = "the selected Kimi account is configured for the Responses API, which does not support video inputs; use a Chat Completions or Anthropic Messages Kimi account or group instead"
)

var (
	errKimiMediaTargetNotAllowed    = errors.New("kimi media target is not allowed")
	errKimiMediaEncodedBodyTooLarge = errors.New("encoded kimi media body exceeds maximum size")
	kimiVideoURLKeyNeedle           = []byte(`"video_url"`)
	kimiInputVideoKeyNeedle         = []byte(`"input_video"`)
	kimiImageURLKeyNeedle           = []byte(`"image_url"`)
	kimiInputImageKeyNeedle         = []byte(`"input_image"`)
	kimiSourceKeyNeedle             = []byte(`"source"`)
	kimiURLKeyNeedle                = []byte(`"url"`)
	kimiJavascriptSchemeNeedle      = []byte("javascript:")
	kimiFileSchemeNeedle            = []byte("file:")
	kimiFTPSchemeNeedle             = []byte("ftp:")
	kimiGopherSchemeNeedle          = []byte("gopher:")
)

// ErrKimiMediaValidation is a sentinel matching any client-side Kimi media
// validation failure (HTTP 400).
var ErrKimiMediaValidation = errors.New("kimi media validation failed")

// IsKimiMediaValidationError reports whether err is a client-side Kimi media
// validation failure (HTTP 400) that describes the request payload rather than
// upstream account health.
func IsKimiMediaValidationError(err error) bool {
	if errors.Is(err, ErrKimiMediaValidation) {
		return true
	}
	var valErr *kimiMediaValidationError
	return errors.As(err, &valErr)
}

type kimiMediaValidationError struct {
	clientMessage string
	internalErr   error
}

func (e *kimiMediaValidationError) Error() string {
	if e == nil {
		return kimiMediaErrInvalidOrUnreachableURL
	}
	return e.clientMessage
}

func (e *kimiMediaValidationError) Is(target error) bool {
	return target == ErrKimiMediaValidation
}

func (e *kimiMediaValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.internalErr
}

type kimiMediaFetcherContextKey struct{}

type kimiMediaFetcher struct {
	client                *http.Client
	sem                   chan struct{}
	imageTimeout          time.Duration
	videoTimeout          time.Duration
	requestDeadline       time.Duration
	maxImageBytes         int64
	maxVideoBytes         int64
	maxTotalRawBytes      int64
	maxUniqueURLs         int
	maxRemoteSlots        int
	maxImages             int
	maxVideos             int
	skipOutboundHostCheck bool
}

var (
	defaultKimiMediaFetcherOnce sync.Once
	defaultKimiMediaFetcherInst *kimiMediaFetcher
)

func getDefaultKimiMediaFetcher() *kimiMediaFetcher {
	defaultKimiMediaFetcherOnce.Do(func() {
		defaultKimiMediaFetcherInst = newKimiMediaFetcher(newDefaultKimiMediaHTTPClient(), false)
	})
	return defaultKimiMediaFetcherInst
}

func kimiMediaFetcherFromContext(ctx context.Context) *kimiMediaFetcher {
	if ctx != nil {
		if f, ok := ctx.Value(kimiMediaFetcherContextKey{}).(*kimiMediaFetcher); ok && f != nil {
			return f
		}
	}
	return getDefaultKimiMediaFetcher()
}

func newKimiMediaFetcher(client *http.Client, skipOutboundHostCheck bool) *kimiMediaFetcher {
	if client == nil {
		client = newDefaultKimiMediaHTTPClient()
	}
	return &kimiMediaFetcher{
		client:                client,
		sem:                   make(chan struct{}, kimiMediaGlobalConcurrency),
		imageTimeout:          kimiMediaImageTimeout,
		videoTimeout:          kimiMediaVideoTimeout,
		requestDeadline:       kimiMediaRequestDeadline,
		maxImageBytes:         kimiMediaMaxImageBytes,
		maxVideoBytes:         kimiMediaMaxVideoBytes,
		maxTotalRawBytes:      kimiMediaMaxTotalRawBytes,
		maxUniqueURLs:         kimiMediaMaxUniqueURLs,
		maxRemoteSlots:        kimiMediaMaxRemoteSlots,
		maxImages:             kimiMediaMaxImages,
		maxVideos:             kimiMediaMaxVideos,
		skipOutboundHostCheck: skipOutboundHostCheck,
	}
}

// newDefaultKimiMediaHTTPClient builds a dedicated pooled direct http.Client
// for fetching untrusted client media URLs:
//   - Proxy is strictly nil (never routes through account.Proxy or env proxies)
//   - DialContext enforces public-only resolved IPs at connect time (anti DNS-rebinding)
//   - DisableCompression preserves upstream Content-Length pre-checks and avoids
//     gzip decompression CPU/amplification on already-compressed media
//   - CheckRedirect enforces scheme, userinfo, control-char, downgrade, hop-count,
//     public host/DNS, and strips all headers except User-Agent on every hop.
func newDefaultKimiMediaHTTPClient() *http.Client {
	policy := urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: true,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           urlvalidator.NewSafeDialContext(policy),
		DisableCompression:    true,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: kimiMediaResponseHeaderTimeout,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: newKimiMediaRedirectGuard(false),
	}
}

func newKimiMediaRedirectGuard(skipOutboundHostCheck bool) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= kimiMediaMaxRedirects {
			return errKimiMediaTargetNotAllowed
		}
		if req == nil || req.URL == nil {
			return errKimiMediaTargetNotAllowed
		}
		if req.Response != nil && containsControlOrBackslash(req.Response.Header.Get("Location")) {
			return errKimiMediaTargetNotAllowed
		}
		if containsControlOrBackslash(req.URL.String()) {
			return errKimiMediaTargetNotAllowed
		}
		if req.URL.User != nil {
			return errKimiMediaTargetNotAllowed
		}
		scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
		if scheme != "http" && scheme != "https" {
			return errKimiMediaTargetNotAllowed
		}
		for _, prev := range via {
			if prev != nil && prev.URL != nil && strings.EqualFold(prev.URL.Scheme, "https") && scheme != "https" {
				return errKimiMediaTargetNotAllowed
			}
		}
		if err := validateKimiMediaParsedHostAndPort(req.Context(), req.URL, skipOutboundHostCheck); err != nil {
			return err
		}
		for k := range req.Header {
			delete(req.Header, k)
		}
		req.Header.Set("User-Agent", kimiMediaUserAgent)
		return nil
	}
}

// shouldInlineKimiMediaURLs gates media URL inlining strictly post-selection
// so non-Kimi accounts and non-Kimi models are never touched.
func shouldInlineKimiMediaURLs(account *Account, upstreamModel string) bool {
	if account != nil && account.Platform == PlatformKimi {
		return true
	}
	return isKimiMediaModel(upstreamModel)
}

func isKimiMediaModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return false
	}
	// Strip leading bracketed routing/display tags such as "[量]kimi-k3.1-pro".
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	if idx := strings.LastIndexByte(m, '/'); idx >= 0 {
		vendor := strings.TrimSpace(m[:idx])
		if vendor == "moonshotai" || vendor == "moonshot" {
			return true
		}
		m = strings.TrimSpace(m[idx+1:])
	}
	switch {
	case m == "kimi",
		strings.HasPrefix(m, "kimi-"),
		strings.HasPrefix(m, "moonshot-"),
		m == "k3",
		strings.HasPrefix(m, "k3-"),
		m == "k3.1",
		strings.HasPrefix(m, "k3.1-"):
		return true
	default:
		return false
	}
}

type kimiMediaCacheKey struct {
	kind   kimiMediaKind
	rawURL string
}

type kimiMediaCachedEntry struct {
	mimeType string
	b64      string
	rawBytes int64
}

type kimiMediaRequestCache struct {
	mu      sync.Mutex
	entries map[kimiMediaCacheKey]kimiMediaCachedEntry
}

func getOrCreateKimiMediaRequestCache(c *gin.Context) *kimiMediaRequestCache {
	if c == nil {
		return &kimiMediaRequestCache{entries: make(map[kimiMediaCacheKey]kimiMediaCachedEntry)}
	}
	if raw, ok := c.Get(kimiMediaInlineCacheGinKey); ok {
		if cache, _ := raw.(*kimiMediaRequestCache); cache != nil {
			return cache
		}
	}
	cache := &kimiMediaRequestCache{entries: make(map[kimiMediaCacheKey]kimiMediaCachedEntry)}
	c.Set(kimiMediaInlineCacheGinKey, cache)
	return cache
}

func (c *kimiMediaRequestCache) get(key kimiMediaCacheKey) (kimiMediaCachedEntry, bool) {
	if c == nil {
		return kimiMediaCachedEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	return entry, ok
}

func (c *kimiMediaRequestCache) set(key kimiMediaCacheKey, entry kimiMediaCachedEntry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[kimiMediaCacheKey]kimiMediaCachedEntry)
	}
	c.entries[key] = entry
}

func clearKimiMediaRequestCache(c *gin.Context) {
	if c == nil {
		return
	}
	if raw, ok := c.Get(kimiMediaInlineCacheGinKey); ok {
		if cache, _ := raw.(*kimiMediaRequestCache); cache != nil {
			cache.mu.Lock()
			clear(cache.entries)
			cache.mu.Unlock()
		}
		c.Set(kimiMediaInlineCacheGinKey, (*kimiMediaRequestCache)(nil))
	}
}

// inlineKimiMediaURLsForRequest rewrites remote http(s) image/video URLs into
// base64 payloads for Kimi targets (post-selection only). It returns the
// original body untouched when no rewrite is needed, never mutates caller's
// body slice in-place, and calls EvictStaleBodyTopSlots when rewritten.
func inlineKimiMediaURLsForRequest(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	upstreamModel string,
	body []byte,
	endpoint kimiMediaEndpoint,
	cfg *config.Config,
) ([]byte, bool, error) {
	if !shouldInlineKimiMediaURLs(account, upstreamModel) {
		return body, false, nil
	}
	if !kimiMediaBodyMayNeedProcessing(body, endpoint) {
		return body, false, nil
	}
	maxBodySize := int64(kimiMediaDefaultMaxBodySize)
	if cfg != nil && cfg.Gateway.MaxBodySize > 0 {
		maxBodySize = cfg.Gateway.MaxBodySize
	}
	fetcher := kimiMediaFetcherFromContext(ctx)
	out, changed, err := fetcher.inlineBody(ctx, c, body, endpoint, maxBodySize)
	if err != nil {
		return nil, false, err
	}
	if changed {
		EvictStaleBodyTopSlots(c, out)
	}
	return out, changed, nil
}

// writeKimiMediaValidationError writes a protocol-appropriate HTTP 400
// invalid_request_error with fixed sanitized client messaging and marks the
// response committed so callers/handlers never failover or double-write.
// Non-validation errors (such as client cancellation) are not written as 400.
func writeKimiMediaValidationError(c *gin.Context, endpoint kimiMediaEndpoint, err error) {
	if c == nil || err == nil {
		return
	}
	var valErr *kimiMediaValidationError
	if !errors.As(err, &valErr) {
		return
	}
	msg := valErr.clientMessage
	if msg == "" {
		msg = kimiMediaErrInvalidOrUnreachableURL
	}
	switch endpoint {
	case kimiMediaEndpointMessages:
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", msg)
	case kimiMediaEndpointChatCompletions:
		writeChatCompletionsError(c, http.StatusBadRequest, "invalid_request_error", msg)
	default:
		MarkResponseCommitted(c)
		c.JSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": msg,
			},
		})
	}
}

// prevalidateKimiResponsesMediaBeforeConversion rejects Responses payloads
// carrying video parts or disallowed media URI schemes before lossy protocol
// conversion (Responses->Chat or Responses->Anthropic) can silently drop them.
func prevalidateKimiResponsesMediaBeforeConversion(account *Account, upstreamModel string, body []byte) error {
	if !shouldInlineKimiMediaURLs(account, upstreamModel) {
		return nil
	}
	if !kimiMediaBodyMayNeedProcessing(body, kimiMediaEndpointResponses) {
		return nil
	}
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil
	}
	root, ok := document.(map[string]any)
	if !ok {
		return nil
	}
	_, err := collectResponsesMediaSlots(root)
	return err
}

func kimiAccountCanFallbackToRawChatCompletionsForVideo(account *Account) bool {
	if account == nil || account.Type != AccountTypeAPIKey {
		return false
	}
	if account.GetAPIProtocol() == APIProtocolResponses || account.IsAnthropicProtocol() || account.UsesOpenAICodexProtocol() {
		return false
	}
	return openai_compat.ResolveResponsesSupport(account.Extra) == openai_compat.ResponsesSupportUnknown
}

func kimiChatBodyHasVideoPart(body []byte) bool {
	if !containsASCIIFold(body, kimiVideoURLKeyNeedle) && !containsASCIIFold(body, kimiInputVideoKeyNeedle) &&
		!bytes.Contains(body, []byte(`\u`)) && !bytes.Contains(body, []byte(`\U`)) {
		return false
	}
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return false
	}
	root, ok := document.(map[string]any)
	if !ok {
		return false
	}
	messages, ok := root["messages"].([]any)
	if !ok {
		return false
	}
	for _, rawMsg := range messages {
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		parts, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		for _, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			t := strings.ToLower(strings.TrimSpace(kimiAsString(part["type"])))
			if t == "video_url" || t == "input_video" {
				return true
			}
		}
	}
	return false
}

func kimiMessagesBodyHasVideoBlock(body []byte) bool {
	if !containsASCIIFold(body, []byte(`"video"`)) &&
		!bytes.Contains(body, []byte(`\u`)) && !bytes.Contains(body, []byte(`\U`)) {
		return false
	}
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return false
	}
	root, ok := document.(map[string]any)
	if !ok {
		return false
	}
	messages, ok := root["messages"].([]any)
	if !ok {
		return false
	}
	for _, rawMsg := range messages {
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		blocks, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		if kimiAnthropicBlocksHaveVideo(blocks, 0) {
			return true
		}
	}
	return false
}

func kimiAnthropicBlocksHaveVideo(blocks []any, depth int) bool {
	if depth > 2 {
		return false
	}
	for _, rawBlock := range blocks {
		block, ok := rawBlock.(map[string]any)
		if !ok {
			continue
		}
		t := strings.ToLower(strings.TrimSpace(kimiAsString(block["type"])))
		if t == "video" {
			return true
		}
		if t == "tool_result" {
			if inner, ok := block["content"].([]any); ok && kimiAnthropicBlocksHaveVideo(inner, depth+1) {
				return true
			}
		}
	}
	return false
}

func newKimiUpstreamResponsesVideoUnsupportedError() error {
	return &kimiMediaValidationError{
		clientMessage: kimiMediaErrUpstreamResponsesVideoUnsupported,
		internalErr:   errors.New("selected kimi responses-configured account cannot accept video input"),
	}
}

func bytesContainsKimiMediaSchemeTrigger(body []byte) bool {
	return bytes.Contains(body, []byte("://")) ||
		bytes.Contains(body, []byte(`:\/`)) ||
		bytes.Contains(body, []byte(`:\\`)) ||
		containsASCIIFold(body, kimiJavascriptSchemeNeedle) ||
		containsASCIIFold(body, kimiFileSchemeNeedle) ||
		containsASCIIFold(body, kimiFTPSchemeNeedle) ||
		containsASCIIFold(body, kimiGopherSchemeNeedle)
}

// kimiMediaBodyMayNeedProcessing performs a zero-alloc byte pre-scan to skip
// JSON parsing for non-media or already-inlined requests.
func kimiMediaBodyMayNeedProcessing(body []byte, endpoint kimiMediaEndpoint) bool {
	if len(body) == 0 {
		return false
	}
	// Any unicode escape could encode keys or schemes (e.g. \u0068ttps://).
	if bytes.Contains(body, []byte(`\u`)) || bytes.Contains(body, []byte(`\U`)) {
		return true
	}
	switch endpoint {
	case kimiMediaEndpointResponses:
		if containsASCIIFold(body, kimiVideoURLKeyNeedle) || containsASCIIFold(body, kimiInputVideoKeyNeedle) {
			return true
		}
		if containsASCIIFold(body, kimiImageURLKeyNeedle) {
			if hasJSONObjectAfterKey(body, kimiImageURLKeyNeedle) || bytesContainsKimiMediaSchemeTrigger(body) {
				return true
			}
		}
		return false
	case kimiMediaEndpointMessages:
		if !containsASCIIFold(body, kimiSourceKeyNeedle) {
			return false
		}
		return containsASCIIFold(body, kimiURLKeyNeedle) || bytesContainsKimiMediaSchemeTrigger(body)
	default: // chat_completions
		if !containsASCIIFold(body, kimiImageURLKeyNeedle) && !containsASCIIFold(body, kimiVideoURLKeyNeedle) &&
			!containsASCIIFold(body, kimiInputImageKeyNeedle) && !containsASCIIFold(body, kimiInputVideoKeyNeedle) {
			return false
		}
		return bytesContainsKimiMediaSchemeTrigger(body)
	}
}

func hasJSONObjectAfterKey(body, key []byte) bool {
	offset := 0
	for offset < len(body) {
		idx := bytes.Index(body[offset:], key)
		if idx < 0 {
			return false
		}
		pos := offset + idx + len(key)
		for pos < len(body) && isJSONWhitespace(body[pos]) {
			pos++
		}
		if pos < len(body) && body[pos] == ':' {
			pos++
			for pos < len(body) && isJSONWhitespace(body[pos]) {
				pos++
			}
			if pos < len(body) && body[pos] == '{' {
				return true
			}
		}
		offset += idx + len(key)
	}
	return false
}

func isJSONWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

type kimiMediaSlotKind int

const (
	kimiMediaSlotChatString kimiMediaSlotKind = iota
	kimiMediaSlotChatObject
	kimiMediaSlotResponsesString
	kimiMediaSlotResponsesObject
	kimiMediaSlotAnthropicSource
)

type kimiMediaRewriteSlot struct {
	slotKind kimiMediaSlotKind
	kind     kimiMediaKind
	parent   map[string]any
	field    string
	rawURL   string
	trimmed  string
	needsGet bool // true for http(s):// downloads; false for pure object->string normalization
}

func (f *kimiMediaFetcher) inlineBody(
	ctx context.Context,
	c *gin.Context,
	body []byte,
	endpoint kimiMediaEndpoint,
	maxBodySize int64,
) ([]byte, bool, error) {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return body, false, nil
	}
	root, ok := document.(map[string]any)
	if !ok {
		return body, false, nil
	}

	var slots []kimiMediaRewriteSlot
	var collectErr error
	switch endpoint {
	case kimiMediaEndpointChatCompletions:
		slots, collectErr = collectChatCompletionsMediaSlots(root)
	case kimiMediaEndpointResponses:
		slots, collectErr = collectResponsesMediaSlots(root)
	case kimiMediaEndpointMessages:
		slots, collectErr = collectAnthropicMessagesMediaSlots(root)
	}
	if collectErr != nil {
		return nil, false, collectErr
	}
	if len(slots) == 0 {
		return body, false, nil
	}

	// Deduplicate remote fetch jobs and enforce item count caps before any network I/O.
	// Also count duplicate references per URL so repeated references cannot bypass
	// the combined 40 MiB raw-byte expansion cap.
	var uniqueJobs []kimiMediaCacheKey
	refCounts := make(map[kimiMediaCacheKey]int64, len(slots))
	totalRemoteSlots := 0
	uniqueImages := 0
	uniqueVideos := 0
	maxRemoteSlots := f.maxRemoteSlots
	if maxRemoteSlots <= 0 {
		maxRemoteSlots = kimiMediaMaxRemoteSlots
	}
	for _, slot := range slots {
		if !slot.needsGet {
			continue
		}
		totalRemoteSlots++
		if totalRemoteSlots > maxRemoteSlots {
			return nil, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrTooManyURLs,
				internalErr:   fmt.Errorf("too many remote media slots: %d > %d", totalRemoteSlots, maxRemoteSlots),
			}
		}
		key := kimiMediaCacheKey{kind: slot.kind, rawURL: slot.trimmed}
		refCounts[key]++
		if refCounts[key] > 1 {
			continue
		}
		if slot.kind == kimiMediaKindVideo {
			uniqueVideos++
		} else {
			uniqueImages++
		}
		if len(uniqueJobs)+1 > f.maxUniqueURLs || uniqueImages > f.maxImages || uniqueVideos > f.maxVideos {
			return nil, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrTooManyURLs,
				internalErr:   fmt.Errorf("too many remote media urls: total=%d images=%d videos=%d", len(uniqueJobs)+1, uniqueImages, uniqueVideos),
			}
		}
		uniqueJobs = append(uniqueJobs, key)
	}

	// Fetch all unique remote URLs with a single total per-request deadline and
	// request-scoped cache so account failover reuses downloaded media.
	resolved := make(map[kimiMediaCacheKey]kimiMediaCachedEntry, len(uniqueJobs))
	if len(uniqueJobs) > 0 {
		if ctx == nil {
			ctx = context.Background()
		}
		reqCtx, cancel := context.WithTimeout(ctx, f.requestDeadline)
		defer cancel()
		var clientReqCtx context.Context
		if c != nil && c.Request != nil && c.Request.Context() != nil {
			clientReqCtx = c.Request.Context()
			if clientReqCtx.Done() != nil {
				stop := context.AfterFunc(clientReqCtx, cancel)
				defer stop()
			}
		}

		cache := getOrCreateKimiMediaRequestCache(c)
		var totalExpandedRawBytes int64
		for _, job := range uniqueJobs {
			if clientReqCtx != nil && clientReqCtx.Err() != nil {
				return nil, false, clientReqCtx.Err()
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil, false, ctx.Err()
			}
			refs := refCounts[job]
			if refs < 1 {
				refs = 1
			}
			if cached, ok := cache.get(job); ok {
				if cached.rawBytes > (f.maxTotalRawBytes-totalExpandedRawBytes)/refs {
					return nil, false, &kimiMediaValidationError{
						clientMessage: kimiMediaErrTotalTooLarge,
						internalErr:   errors.New("cached media expanded size exceeds total request byte budget"),
					}
				}
				totalExpandedRawBytes += cached.rawBytes * refs
				resolved[job] = cached
				continue
			}

			remainingExpandedBudget := f.maxTotalRawBytes - totalExpandedRawBytes
			perItemExpandedCap := remainingExpandedBudget / refs
			if perItemExpandedCap <= 0 {
				return nil, false, &kimiMediaValidationError{
					clientMessage: kimiMediaErrTotalTooLarge,
					internalErr:   errors.New("total media byte budget exhausted"),
				}
			}

			entry, err := f.fetchAndValidateMedia(reqCtx, job.kind, job.rawURL, perItemExpandedCap)
			if err != nil {
				if clientReqCtx != nil && clientReqCtx.Err() != nil {
					return nil, false, clientReqCtx.Err()
				}
				if errors.Is(ctx.Err(), context.Canceled) {
					return nil, false, ctx.Err()
				}
				logger.L().Debug("kimi media url inline rejected",
					zap.String("endpoint", string(endpoint)),
					zap.String("kind", string(job.kind)),
					zap.Error(err),
				)
				return nil, false, err
			}
			totalExpandedRawBytes += entry.rawBytes * refs
			cache.set(job, entry)
			resolved[job] = entry
		}
	}

	// Pre-check projected body size before constructing data URIs or marshaling
	// so repeated references to large media cannot trigger an OOM allocation.
	projectedSize := int64(len(body))
	for _, slot := range slots {
		if !slot.needsGet {
			continue
		}
		entry := resolved[kimiMediaCacheKey{kind: slot.kind, rawURL: slot.trimmed}]
		var added int64
		if slot.slotKind == kimiMediaSlotAnthropicSource {
			added = int64(len(entry.b64)+len(entry.mimeType)+32) - int64(len(slot.rawURL))
		} else {
			added = int64(len("data:")+len(entry.mimeType)+len(";base64,")+len(entry.b64)) - int64(len(slot.rawURL))
		}
		if added > 0 {
			projectedSize += added
		}
		if projectedSize > maxBodySize {
			return nil, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrBodyTooLarge,
				internalErr:   fmt.Errorf("projected body size %d exceeds max %d", projectedSize, maxBodySize),
			}
		}
	}

	// Build each data URI once per unique URL so duplicate references share the
	// same immutable backing string instead of allocating repeated copies.
	dataURIs := make(map[kimiMediaCacheKey]string, len(resolved))
	getDataURI := func(key kimiMediaCacheKey) string {
		if uri, ok := dataURIs[key]; ok {
			return uri
		}
		entry := resolved[key]
		uri := "data:" + entry.mimeType + ";base64," + entry.b64
		dataURIs[key] = uri
		return uri
	}

	// Apply rewrites to decoded JSON tree and abort early if inserted media
	// payloads alone already exceed maxBodySize.
	var totalInsertedBytes int64
	for _, slot := range slots {
		key := kimiMediaCacheKey{kind: slot.kind, rawURL: slot.trimmed}
		switch slot.slotKind {
		case kimiMediaSlotChatString, kimiMediaSlotChatObject:
			uri := getDataURI(key)
			slot.parent[slot.field] = uri
			totalInsertedBytes += int64(len(uri))
		case kimiMediaSlotResponsesString:
			uri := getDataURI(key)
			slot.parent[slot.field] = uri
			totalInsertedBytes += int64(len(uri))
		case kimiMediaSlotResponsesObject:
			if slot.needsGet {
				uri := getDataURI(key)
				slot.parent[slot.field] = uri
				totalInsertedBytes += int64(len(uri))
			} else {
				slot.parent[slot.field] = slot.trimmed
				totalInsertedBytes += int64(len(slot.trimmed))
			}
		case kimiMediaSlotAnthropicSource:
			entry := resolved[key]
			slot.parent["type"] = "base64"
			slot.parent["media_type"] = entry.mimeType
			slot.parent["data"] = entry.b64
			delete(slot.parent, "url")
			totalInsertedBytes += int64(len(entry.b64)) + int64(len(entry.mimeType))
		}
		if totalInsertedBytes > maxBodySize {
			return nil, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrBodyTooLarge,
				internalErr:   fmt.Errorf("inlined media payload %d exceeds max %d", totalInsertedBytes, maxBodySize),
			}
		}
	}

	encoded, err := marshalKimiMediaJSONBounded(root, maxBodySize)
	if err != nil {
		if errors.Is(err, errKimiMediaEncodedBodyTooLarge) {
			return nil, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrBodyTooLarge,
				internalErr:   fmt.Errorf("encoded body exceeds max %d", maxBodySize),
			}
		}
		return nil, false, fmt.Errorf("marshal kimi media inlined request: %w", err)
	}
	return encoded, true, nil
}

type kimiMediaBoundedBuffer struct {
	buf   bytes.Buffer
	limit int64
}

func (w *kimiMediaBoundedBuffer) Write(p []byte) (int, error) {
	if int64(len(p)) > w.limit-int64(w.buf.Len()) {
		return 0, errKimiMediaEncodedBodyTooLarge
	}
	return w.buf.Write(p)
}

func marshalKimiMediaJSONBounded(v any, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = kimiMediaDefaultMaxBodySize
	}
	// json.Encoder.Encode appends a single trailing '\n', so allow maxBytes+1
	// during encoding and trim the trailing newline before the final check.
	limit := maxBytes
	if limit < math.MaxInt64 {
		limit++
	}
	w := &kimiMediaBoundedBuffer{limit: limit}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := w.buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	if int64(len(out)) > maxBytes {
		return nil, errKimiMediaEncodedBodyTooLarge
	}
	return out, nil
}

type kimiMediaURIClass int

const (
	kimiMediaURIPassthrough kimiMediaURIClass = iota // empty, data:..., ms://...
	kimiMediaURIHTTP                                 // http://... or https://...
	kimiMediaURIRejected                             // file://, ftp://, gopher://, javascript:, control chars, etc.
)

func classifyKimiMediaURI(raw string, allowEmpty bool) (kimiMediaURIClass, string) {
	if containsControlOrBackslash(raw) {
		return kimiMediaURIRejected, ""
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if allowEmpty {
			return kimiMediaURIPassthrough, ""
		}
		return kimiMediaURIRejected, ""
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "ms://") {
		return kimiMediaURIPassthrough, trimmed
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return kimiMediaURIHTTP, trimmed
	}
	return kimiMediaURIRejected, ""
}

func collectChatCompletionsMediaSlots(root map[string]any) ([]kimiMediaRewriteSlot, error) {
	messages, ok := root["messages"].([]any)
	if !ok {
		return nil, nil
	}
	var slots []kimiMediaRewriteSlot
	for _, rawMsg := range messages {
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		parts, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		for _, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			partType := strings.ToLower(strings.TrimSpace(kimiAsString(part["type"])))
			switch partType {
			case "image_url", "input_image":
				slot, hasSlot, err := inspectChatMediaField(part, "image_url", kimiMediaKindImage)
				if err != nil {
					return nil, err
				}
				if hasSlot {
					slots = append(slots, slot)
				}
			case "video_url", "input_video":
				slot, hasSlot, err := inspectChatMediaField(part, "video_url", kimiMediaKindVideo)
				if err != nil {
					return nil, err
				}
				if hasSlot {
					slots = append(slots, slot)
				}
			}
		}
	}
	return slots, nil
}

func inspectChatMediaField(part map[string]any, field string, kind kimiMediaKind) (kimiMediaRewriteSlot, bool, error) {
	val, exists := part[field]
	if !exists || val == nil {
		return kimiMediaRewriteSlot{}, false, nil
	}
	switch typed := val.(type) {
	case string:
		class, trimmed := classifyKimiMediaURI(typed, true)
		switch class {
		case kimiMediaURIPassthrough:
			return kimiMediaRewriteSlot{}, false, nil
		case kimiMediaURIHTTP:
			return kimiMediaRewriteSlot{
				slotKind: kimiMediaSlotChatString,
				kind:     kind,
				parent:   part,
				field:    field,
				rawURL:   typed,
				trimmed:  trimmed,
				needsGet: true,
			}, true, nil
		default:
			return kimiMediaRewriteSlot{}, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrInvalidOrUnreachableURL,
				internalErr:   errors.New("unsupported media uri scheme in chat part"),
			}
		}
	case map[string]any:
		rawURL, ok := typed["url"].(string)
		if !ok {
			return kimiMediaRewriteSlot{}, false, nil
		}
		class, trimmed := classifyKimiMediaURI(rawURL, true)
		switch class {
		case kimiMediaURIPassthrough:
			return kimiMediaRewriteSlot{}, false, nil
		case kimiMediaURIHTTP:
			return kimiMediaRewriteSlot{
				slotKind: kimiMediaSlotChatObject,
				kind:     kind,
				parent:   typed,
				field:    "url",
				rawURL:   rawURL,
				trimmed:  trimmed,
				needsGet: true,
			}, true, nil
		default:
			return kimiMediaRewriteSlot{}, false, &kimiMediaValidationError{
				clientMessage: kimiMediaErrInvalidOrUnreachableURL,
				internalErr:   errors.New("unsupported media uri scheme in chat part object"),
			}
		}
	default:
		return kimiMediaRewriteSlot{}, false, nil
	}
}

func kimiResponsesRootHasVideoPart(root map[string]any) bool {
	input, ok := root["input"].([]any)
	if !ok {
		if single, ok := root["input"].(map[string]any); ok {
			return kimiResponsesPartIsVideo(single) ||
				kimiResponsesContainerHasVideo(single["content"]) ||
				kimiResponsesContainerHasVideo(single["output"])
		}
		return false
	}
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		if kimiResponsesPartIsVideo(item) {
			return true
		}
		if kimiResponsesContainerHasVideo(item["content"]) {
			return true
		}
		if kimiResponsesContainerHasVideo(item["output"]) {
			return true
		}
	}
	return false
}

func kimiResponsesContainerHasVideo(val any) bool {
	switch typed := val.(type) {
	case map[string]any:
		return kimiResponsesPartIsVideo(typed)
	case []any:
		for _, elem := range typed {
			if part, ok := elem.(map[string]any); ok && kimiResponsesPartIsVideo(part) {
				return true
			}
		}
	}
	return false
}

func kimiResponsesPartIsVideo(part map[string]any) bool {
	partType := strings.ToLower(strings.TrimSpace(kimiAsString(part["type"])))
	return partType == "video_url" || partType == "input_video"
}

func collectResponsesMediaSlots(root map[string]any) ([]kimiMediaRewriteSlot, error) {
	// Always detect unsupported video inputs first so an earlier malformed
	// input_image never masks the actionable video error.
	if kimiResponsesRootHasVideoPart(root) {
		return nil, &kimiMediaValidationError{
			clientMessage: kimiMediaErrResponsesVideoUnsupported,
			internalErr:   errors.New("video part not supported on kimi responses endpoint"),
		}
	}
	input, ok := root["input"].([]any)
	if !ok {
		return nil, nil
	}
	var slots []kimiMediaRewriteSlot
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		itemSlots, err := inspectResponsesPart(item)
		if err != nil {
			return nil, err
		}
		slots = append(slots, itemSlots...)

		itemType := strings.ToLower(strings.TrimSpace(kimiAsString(item["type"])))
		role := strings.ToLower(strings.TrimSpace(kimiAsString(item["role"])))
		if itemType == "message" || role != "" {
			contentSlots, err := inspectResponsesContentContainer(item["content"])
			if err != nil {
				return nil, err
			}
			slots = append(slots, contentSlots...)
		}
		if itemType == "function_call_output" {
			outputSlots, err := inspectResponsesContentContainer(item["output"])
			if err != nil {
				return nil, err
			}
			slots = append(slots, outputSlots...)
		}
	}
	return slots, nil
}

func inspectResponsesContentContainer(val any) ([]kimiMediaRewriteSlot, error) {
	if val == nil {
		return nil, nil
	}
	switch typed := val.(type) {
	case map[string]any:
		return inspectResponsesPart(typed)
	case []any:
		var slots []kimiMediaRewriteSlot
		for _, elem := range typed {
			part, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			partSlots, err := inspectResponsesPart(part)
			if err != nil {
				return nil, err
			}
			slots = append(slots, partSlots...)
		}
		return slots, nil
	default:
		return nil, nil
	}
}

func inspectResponsesPart(part map[string]any) ([]kimiMediaRewriteSlot, error) {
	partType := strings.ToLower(strings.TrimSpace(kimiAsString(part["type"])))
	switch partType {
	case "video_url", "input_video":
		return nil, &kimiMediaValidationError{
			clientMessage: kimiMediaErrResponsesVideoUnsupported,
			internalErr:   errors.New("video part not supported on kimi responses endpoint"),
		}
	case "input_image", "image_url":
		val, exists := part["image_url"]
		if !exists || val == nil {
			return nil, nil
		}
		switch typed := val.(type) {
		case string:
			class, trimmed := classifyKimiMediaURI(typed, true)
			switch class {
			case kimiMediaURIPassthrough:
				return nil, nil
			case kimiMediaURIHTTP:
				return []kimiMediaRewriteSlot{{
					slotKind: kimiMediaSlotResponsesString,
					kind:     kimiMediaKindImage,
					parent:   part,
					field:    "image_url",
					rawURL:   typed,
					trimmed:  trimmed,
					needsGet: true,
				}}, nil
			default:
				return nil, &kimiMediaValidationError{
					clientMessage: kimiMediaErrInvalidOrUnreachableURL,
					internalErr:   errors.New("unsupported image uri scheme in responses input_image"),
				}
			}
		case map[string]any:
			rawURL, ok := typed["url"].(string)
			if !ok {
				return nil, &kimiMediaValidationError{
					clientMessage: kimiMediaErrInvalidOrUnreachableURL,
					internalErr:   errors.New("missing url in responses input_image object"),
				}
			}
			class, trimmed := classifyKimiMediaURI(rawURL, false)
			switch class {
			case kimiMediaURIPassthrough:
				// Normalize {"url": "data:..."} -> "data:..." because Kimi /v1/responses
				// rejects object-shaped image_url.
				return []kimiMediaRewriteSlot{{
					slotKind: kimiMediaSlotResponsesObject,
					kind:     kimiMediaKindImage,
					parent:   part,
					field:    "image_url",
					rawURL:   rawURL,
					trimmed:  trimmed,
					needsGet: false,
				}}, nil
			case kimiMediaURIHTTP:
				return []kimiMediaRewriteSlot{{
					slotKind: kimiMediaSlotResponsesObject,
					kind:     kimiMediaKindImage,
					parent:   part,
					field:    "image_url",
					rawURL:   rawURL,
					trimmed:  trimmed,
					needsGet: true,
				}}, nil
			default:
				return nil, &kimiMediaValidationError{
					clientMessage: kimiMediaErrInvalidOrUnreachableURL,
					internalErr:   errors.New("unsupported image uri scheme in responses input_image object"),
				}
			}
		}
	}
	return nil, nil
}

func collectAnthropicMessagesMediaSlots(root map[string]any) ([]kimiMediaRewriteSlot, error) {
	messages, ok := root["messages"].([]any)
	if !ok {
		return nil, nil
	}
	var slots []kimiMediaRewriteSlot
	for _, rawMsg := range messages {
		msg, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		blocks, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		msgSlots, err := collectAnthropicBlockMediaSlots(blocks, 0)
		if err != nil {
			return nil, err
		}
		slots = append(slots, msgSlots...)
	}
	return slots, nil
}

func collectAnthropicBlockMediaSlots(blocks []any, depth int) ([]kimiMediaRewriteSlot, error) {
	if depth > 2 {
		return nil, nil
	}
	var slots []kimiMediaRewriteSlot
	for _, rawBlock := range blocks {
		block, ok := rawBlock.(map[string]any)
		if !ok {
			continue
		}
		blockType := strings.ToLower(strings.TrimSpace(kimiAsString(block["type"])))
		switch blockType {
		case "tool_result":
			if inner, ok := block["content"].([]any); ok {
				nested, err := collectAnthropicBlockMediaSlots(inner, depth+1)
				if err != nil {
					return nil, err
				}
				slots = append(slots, nested...)
			}
		case "image", "video":
			kind := kimiMediaKindImage
			if blockType == "video" {
				kind = kimiMediaKindVideo
			}
			src, ok := block["source"].(map[string]any)
			if !ok {
				continue
			}
			srcType := strings.ToLower(strings.TrimSpace(kimiAsString(src["type"])))
			if srcType == "base64" {
				continue
			}
			rawURL, hasURL := src["url"].(string)
			if srcType != "url" && !hasURL {
				continue
			}
			class, trimmed := classifyKimiMediaURI(rawURL, false)
			switch class {
			case kimiMediaURIPassthrough:
				// Preserve data:... and ms://... untouched.
				continue
			case kimiMediaURIHTTP:
				slots = append(slots, kimiMediaRewriteSlot{
					slotKind: kimiMediaSlotAnthropicSource,
					kind:     kind,
					parent:   src,
					field:    "url",
					rawURL:   rawURL,
					trimmed:  trimmed,
					needsGet: true,
				})
			default:
				return nil, &kimiMediaValidationError{
					clientMessage: kimiMediaErrInvalidOrUnreachableURL,
					internalErr:   errors.New("unsupported media uri scheme in anthropic source"),
				}
			}
		}
	}
	return slots, nil
}

func kimiAsString(v any) string {
	s, _ := v.(string)
	return s
}

func validateKimiMediaRawURL(ctx context.Context, rawURL string, skipOutboundHostCheck bool) (string, error) {
	if containsControlOrBackslash(rawURL) {
		return "", errKimiMediaTargetNotAllowed
	}
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errKimiMediaTargetNotAllowed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", errKimiMediaTargetNotAllowed
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errKimiMediaTargetNotAllowed
	}
	if parsed.User != nil {
		return "", errKimiMediaTargetNotAllowed
	}
	if err := validateKimiMediaParsedHostAndPort(ctx, parsed, skipOutboundHostCheck); err != nil {
		return "", err
	}
	// Return trimmed verbatim — NEVER re-serialize via parsed.String() so signed
	// OSS/COS/S3/QQ URLs retain exact path, trailing slash, and query bytes.
	return trimmed, nil
}

func validateKimiMediaParsedHostAndPort(ctx context.Context, parsed *url.URL, skipOutboundHostCheck bool) error {
	if parsed == nil || parsed.Host == "" {
		return errKimiMediaTargetNotAllowed
	}
	if port := parsed.Port(); port != "" {
		num, err := strconv.Atoi(port)
		if err != nil || num <= 0 || num > 65535 {
			return errKimiMediaTargetNotAllowed
		}
	} else if strings.Contains(parsed.Host, ":") && !strings.HasSuffix(parsed.Host, "]") {
		// Reject malformed empty or non-numeric ports such as "example.com:/a".
		if _, p, err := net.SplitHostPort(parsed.Host); err != nil || p == "" {
			return errKimiMediaTargetNotAllowed
		}
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" || strings.TrimRight(host, ".") == "" {
		return errKimiMediaTargetNotAllowed
	}
	if skipOutboundHostCheck {
		return nil
	}
	if isBlockedMetadataHostname(host) || urlvalidator.IsBlockedHost(host) {
		return errKimiMediaTargetNotAllowed
	}
	if err := urlvalidator.ValidateOutboundHost(ctx, host, false); err != nil {
		return errKimiMediaTargetNotAllowed
	}
	return nil
}

func (f *kimiMediaFetcher) fetchAndValidateMedia(
	ctx context.Context,
	kind kimiMediaKind,
	rawURL string,
	remainingTotalBudget int64,
) (kimiMediaCachedEntry, error) {
	maxItemBytes := f.maxImageBytes
	perURLTimeout := f.imageTimeout
	itemTooLargeMsg := kimiMediaErrImageTooLarge
	if kind == kimiMediaKindVideo {
		maxItemBytes = f.maxVideoBytes
		perURLTimeout = f.videoTimeout
		itemTooLargeMsg = kimiMediaErrVideoTooLarge
	}

	urlCtx, cancel := context.WithTimeout(ctx, perURLTimeout)
	defer cancel()

	validatedURL, err := validateKimiMediaRawURL(urlCtx, rawURL, f.skipOutboundHostCheck)
	if err != nil {
		if errors.Is(urlCtx.Err(), context.DeadlineExceeded) {
			return kimiMediaCachedEntry{}, &kimiMediaValidationError{
				clientMessage: kimiMediaErrTimeout,
				internalErr:   urlCtx.Err(),
			}
		}
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrInvalidOrUnreachableURL,
			internalErr:   err,
		}
	}

	// Acquire global concurrency slot while respecting context cancellation/timeout.
	select {
	case f.sem <- struct{}{}:
		defer func() { <-f.sem }()
	case <-urlCtx.Done():
		msg := kimiMediaErrInvalidOrUnreachableURL
		if errors.Is(urlCtx.Err(), context.DeadlineExceeded) {
			msg = kimiMediaErrTimeout
		}
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: msg,
			internalErr:   urlCtx.Err(),
		}
	}

	req, err := http.NewRequestWithContext(urlCtx, http.MethodGet, validatedURL, nil)
	if err != nil {
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrInvalidOrUnreachableURL,
			internalErr:   err,
		}
	}
	req.Header.Set("User-Agent", kimiMediaUserAgent)

	resp, err := f.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(urlCtx.Err(), context.DeadlineExceeded) {
			return kimiMediaCachedEntry{}, &kimiMediaValidationError{
				clientMessage: kimiMediaErrTimeout,
				internalErr:   err,
			}
		}
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrInvalidOrUnreachableURL,
			internalErr:   err,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrInvalidOrUnreachableURL,
			internalErr:   fmt.Errorf("remote media returned status %d", resp.StatusCode),
		}
	}

	if resp.ContentLength > maxItemBytes {
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: itemTooLargeMsg,
			internalErr:   fmt.Errorf("content-length %d exceeds item limit %d", resp.ContentLength, maxItemBytes),
		}
	}
	if resp.ContentLength > remainingTotalBudget {
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrTotalTooLarge,
			internalErr:   fmt.Errorf("content-length %d exceeds remaining total budget %d", resp.ContentLength, remainingTotalBudget),
		}
	}

	readCap := maxItemBytes
	if remainingTotalBudget < readCap {
		readCap = remainingTotalBudget
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, readCap+1))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(urlCtx.Err(), context.DeadlineExceeded) {
			return kimiMediaCachedEntry{}, &kimiMediaValidationError{
				clientMessage: kimiMediaErrTimeout,
				internalErr:   err,
			}
		}
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrInvalidOrUnreachableURL,
			internalErr:   err,
		}
	}
	if int64(len(data)) > maxItemBytes {
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: itemTooLargeMsg,
			internalErr:   fmt.Errorf("body size %d exceeds item limit %d", len(data), maxItemBytes),
		}
	}
	if int64(len(data)) > remainingTotalBudget {
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrTotalTooLarge,
			internalErr:   fmt.Errorf("body size %d exceeds remaining total budget %d", len(data), remainingTotalBudget),
		}
	}

	var canonicalMIME string
	switch kind {
	case kimiMediaKindImage:
		canonicalMIME, err = ValidateRasterImageBytes(data)
		if err != nil {
			return kimiMediaCachedEntry{}, &kimiMediaValidationError{
				clientMessage: kimiMediaErrInvalidImageFormat,
				internalErr:   err,
			}
		}
	case kimiMediaKindVideo:
		canonicalMIME, err = ValidateVideoContainerBytes(data)
		if err != nil {
			return kimiMediaCachedEntry{}, &kimiMediaValidationError{
				clientMessage: kimiMediaErrInvalidVideoFormat,
				internalErr:   err,
			}
		}
	default:
		return kimiMediaCachedEntry{}, &kimiMediaValidationError{
			clientMessage: kimiMediaErrInvalidOrUnreachableURL,
			internalErr:   errors.New("unknown media kind"),
		}
	}

	return kimiMediaCachedEntry{
		mimeType: canonicalMIME,
		b64:      base64.StdEncoding.EncodeToString(data),
		rawBytes: int64(len(data)),
	}, nil
}

var (
	allowedISOBMFFMP4Brands = map[string]struct{}{
		"isom": {}, "iso2": {}, "iso3": {}, "iso4": {}, "iso5": {}, "iso6": {},
		"mp41": {}, "mp42": {}, "mp71": {}, "mp4v": {},
		"avc1": {}, "hvc1": {}, "hev1": {}, "av01": {},
		"m4v ": {}, "M4V ": {}, "M4VH": {}, "M4VP": {},
		"f4v ": {}, "dash": {}, "msdh": {}, "msix": {}, "nvr1": {},
		"3gp4": {}, "3gp5": {}, "3gp6": {}, "3gp7": {}, "3gp8": {}, "3gp9": {},
		"3g2a": {}, "3g2b": {}, "3g2c": {},
	}
	blockedISOBMFFNonVideoBrands = map[string]struct{}{
		"avif": {}, "avis": {}, "heic": {}, "heix": {}, "hevc": {}, "hevx": {},
		"heim": {}, "heis": {}, "hevm": {}, "hevs": {}, "mif1": {}, "msf1": {},
		"jp2 ": {}, "jpx ": {}, "jpm ": {}, "m4a ": {}, "M4A ": {}, "M4B ": {}, "M4P ": {},
	}
)

// ValidateVideoContainerBytes strictly validates container magic bytes and
// structural headers for MP4/MOV/3GP (ISO-BMFF ftyp), WebM/Matroska (EBML +
// DocType), AVI (RIFF....AVI ), OGG (OggS), and FLV (FLV\x01), returning the
// canonical video MIME type. HTML, text, JSON, SVG, and image formats are rejected.
func ValidateVideoContainerBytes(data []byte) (string, error) {
	if len(data) < 12 {
		return "", errors.New("video payload too small")
	}

	// 1. ISO-BMFF (MP4 / MOV / 3GP): ftyp box at offset 4.
	if len(data) >= 16 && data[4] == 'f' && data[5] == 't' && data[6] == 'y' && data[7] == 'p' {
		return sniffISOBMFFVideo(data)
	}

	// 2. EBML (WebM / Matroska): magic 0x1A 0x45 0xDF 0xA3 + DocType element.
	if len(data) >= 16 && data[0] == 0x1a && data[1] == 0x45 && data[2] == 0xdf && data[3] == 0xa3 {
		return sniffEBMLVideo(data)
	}

	// 3. AVI: RIFF<size>AVI
	if data[0] == 'R' && data[1] == 'I' && data[2] == 'F' && data[3] == 'F' &&
		data[8] == 'A' && data[9] == 'V' && data[10] == 'I' && data[11] == ' ' {
		if binary.LittleEndian.Uint32(data[4:8]) < 4 {
			return "", errors.New("invalid avi riff size")
		}
		return "video/x-msvideo", nil
	}

	// 4. OGG: OggS + version 0 + valid header type + segment table in bounds.
	if len(data) >= 28 && data[0] == 'O' && data[1] == 'g' && data[2] == 'g' && data[3] == 'S' {
		if data[4] == 0x00 && data[5] <= 0x07 && 27+int(data[26]) <= len(data) {
			return "video/ogg", nil
		}
		return "", errors.New("invalid ogg container header")
	}

	// 5. FLV: FLV\x01 + video flag bit + valid header length.
	if len(data) >= 13 && data[0] == 'F' && data[1] == 'L' && data[2] == 'V' && data[3] == 0x01 {
		flags := data[4]
		dataOffset := binary.BigEndian.Uint32(data[5:9])
		if flags&^0x05 == 0 && flags&0x01 != 0 && dataOffset >= 9 && uint64(dataOffset) <= uint64(len(data)) {
			return "video/x-flv", nil
		}
		return "", errors.New("invalid flv container header")
	}

	return "", errors.New("unsupported video container")
}

func sniffISOBMFFVideo(data []byte) (string, error) {
	boxSize := uint64(binary.BigEndian.Uint32(data[0:4]))
	brandOffset := 8
	compatOffset := 16
	if boxSize == 1 {
		if len(data) < 24 {
			return "", errors.New("truncated extended ftyp box")
		}
		boxSize = binary.BigEndian.Uint64(data[8:16])
		brandOffset = 16
		compatOffset = 24
	}
	if boxSize < uint64(compatOffset) || boxSize > uint64(len(data)) || (boxSize-uint64(compatOffset))%4 != 0 {
		return "", errors.New("invalid ftyp box size")
	}

	majorBrand := string(data[brandOffset : brandOffset+4])
	if _, blocked := blockedISOBMFFNonVideoBrands[majorBrand]; blocked {
		return "", fmt.Errorf("non-video iso-bmff brand %q", majorBrand)
	}
	if majorBrand == "qt  " {
		return "video/quicktime", nil
	}
	if _, ok := allowedISOBMFFMP4Brands[majorBrand]; ok {
		return "video/mp4", nil
	}

	end := int(boxSize)
	for off := compatOffset; off+4 <= end; off += 4 {
		brand := string(data[off : off+4])
		if brand == "qt  " {
			return "video/quicktime", nil
		}
		if _, ok := allowedISOBMFFMP4Brands[brand]; ok {
			return "video/mp4", nil
		}
	}
	return "", fmt.Errorf("unsupported iso-bmff brand %q", majorBrand)
}

func sniffEBMLVideo(data []byte) (string, error) {
	headerSize, sizeLen, ok := parseEBMLVINT(data[4:], true)
	if !ok || headerSize == 0 {
		return "", errors.New("invalid ebml header size")
	}
	pos := 4 + sizeLen
	if headerSize > uint64(len(data)-pos) {
		return "", errors.New("truncated ebml header")
	}
	headerEnd := pos + int(headerSize)
	if headerEnd > 4096 {
		headerEnd = 4096
	}
	for pos < headerEnd {
		elemID, idLen, idOK := parseEBMLVINT(data[pos:headerEnd], false)
		if !idOK {
			return "", errors.New("invalid ebml element id")
		}
		pos += idLen
		elemSize, szLen, szOK := parseEBMLVINT(data[pos:headerEnd], true)
		if !szOK {
			return "", errors.New("invalid ebml element size")
		}
		pos += szLen
		if elemSize > uint64(headerEnd-pos) {
			return "", errors.New("truncated ebml element")
		}
		elemEnd := pos + int(elemSize)
		if elemID == 0x4282 {
			docType := strings.TrimRight(string(data[pos:elemEnd]), "\x00")
			switch docType {
			case "webm":
				return "video/webm", nil
			case "matroska":
				return "video/x-matroska", nil
			default:
				return "", fmt.Errorf("unsupported ebml doctype %q", docType)
			}
		}
		pos = elemEnd
	}
	return "", errors.New("ebml header missing doctype")
}

func parseEBMLVINT(buf []byte, maskMarker bool) (uint64, int, bool) {
	if len(buf) == 0 || buf[0] == 0 {
		return 0, 0, false
	}
	first := buf[0]
	length := 1
	mask := byte(0x80)
	for mask > 0 && (first&mask) == 0 {
		mask >>= 1
		length++
	}
	if mask == 0 || length > 8 || length > len(buf) {
		return 0, 0, false
	}
	var val uint64
	if maskMarker {
		val = uint64(first & (mask - 1))
	} else {
		val = uint64(first)
	}
	for i := 1; i < length; i++ {
		val = (val << 8) | uint64(buf[i])
	}
	return val, length, true
}
