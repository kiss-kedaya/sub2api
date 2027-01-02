package service

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// isSub2APIUpstreamAccount reports whether account is an API-Key relay whose
// upstream billing probe identified it as a sub2api node. Uses a zero-alloc
// fast path over the decoded extra map before falling back to JSON decoding.
func isSub2APIUpstreamAccount(account *Account) bool {
	if account == nil || account.Type != AccountTypeAPIKey || account.Extra == nil {
		return false
	}
	raw, ok := account.Extra[UpstreamBillingProbeExtraKey]
	if !ok || raw == nil {
		return false
	}
	switch snap := raw.(type) {
	case *UpstreamBillingProbeSnapshot:
		return snap != nil && normalizeUpstreamKind(snap.UpstreamKind) == UpstreamKindSub2API
	case UpstreamBillingProbeSnapshot:
		return normalizeUpstreamKind(snap.UpstreamKind) == UpstreamKindSub2API
	case map[string]any:
		kind, _ := snap["upstream_kind"].(string)
		return normalizeUpstreamKind(kind) == UpstreamKindSub2API
	default:
		decoded := decodeUpstreamBillingProbeSnapshot(account.Extra)
		return decoded != nil && normalizeUpstreamKind(decoded.UpstreamKind) == UpstreamKindSub2API
	}
}

// resolveOpenAIAPIKeyAffinityRaw returns a stable session affinity seed for
// API-Key upstream propagation:
//  1. Explicit inbound headers (all 7 recognized OpenAI session headers)
//  2. Explicit prompt_cache_key parameter or body field
//  3. Anchored content-derived session seed (only when allowContentFallback is
//     true, i.e., upstream_kind=sub2api relays where multi-hop sticky headers
//     are safe and required for headerless traffic).
func resolveOpenAIAPIKeyAffinityRaw(c *gin.Context, body []byte, explicitPromptCacheKey string, allowContentFallback bool) string {
	if raw := sanitizeSessionID(explicitOpenAIHeaderSessionID(c)); raw != "" {
		return raw
	}
	if raw := sanitizeSessionID(explicitPromptCacheKey); raw != "" {
		return raw
	}
	if len(body) > 0 {
		if raw := sanitizeSessionID(openAIRequestPayloadField(c, body, "prompt_cache_key").String()); raw != "" {
			return raw
		}
		if allowContentFallback {
			if seed := deriveOpenAIAnchoredContentSessionSeed(body); seed != "" {
				return seed
			}
		}
	}
	return ""
}

// applyOpenAIAPIKeyOutboundSessionHeaders normalizes inbound session affinity
// (from all 7 recognized inbound headers, prompt_cache_key, or—for sub2api
// relays—anchored content hash) into canonical outbound session_id and
// conversation_id headers on API-Key requests.
//
// preIsolatedKey, when non-empty, is an already tenant-isolated key derived by
// maybeInjectSub2APIResponsesPromptCacheKey from the pre-injection request so
// header propagation does not double-hash the injected prompt_cache_key.
//
// Non-canonical inbound headers (such as X-OpenCode-Session or X-Session-Id)
// are never forwarded raw to third-party upstreams: they are tenant-isolated
// with apiKeyID via isolateOpenAISessionID, preventing both private identifier
// disclosure and cross-tenant collisions on shared relays.
func applyOpenAIAPIKeyOutboundSessionHeaders(
	c *gin.Context,
	account *Account,
	body []byte,
	explicitPromptCacheKey string,
	preIsolatedKey string,
	headers http.Header,
) string {
	if account == nil || account.Type != AccountTypeAPIKey || account.UsesOpenAICodexProtocol() || account.Platform == PlatformGrok || headers == nil {
		return ""
	}

	existingSession := sanitizeSessionID(headers.Get("session_id"))
	existingConversation := sanitizeSessionID(headers.Get("conversation_id"))
	if existingSession != "" || existingConversation != "" {
		if existingSession == "" {
			headers.Set("session_id", existingConversation)
			existingSession = existingConversation
		}
		if existingConversation == "" {
			headers.Set("conversation_id", existingSession)
		}
		return existingSession
	}

	if isolated := sanitizeSessionID(preIsolatedKey); isolated != "" {
		headers.Set("session_id", isolated)
		headers.Set("conversation_id", isolated)
		return isolated
	}

	raw := resolveOpenAIAPIKeyAffinityRaw(c, body, explicitPromptCacheKey, isSub2APIUpstreamAccount(account))
	if raw == "" {
		return ""
	}
	isolated := isolateOpenAISessionID(getAPIKeyIDFromContext(c), raw)
	if isolated == "" {
		return ""
	}
	headers.Set("session_id", isolated)
	headers.Set("conversation_id", isolated)
	return isolated
}

// maybeInjectSub2APIResponsesPromptCacheKey injects a deterministic,
// tenant-isolated prompt_cache_key into OpenAI Responses bodies forwarded to
// sub2api API-Key relays when the client omitted prompt_cache_key and the
// target model supports Responses prompt_cache_key (GPT-5/Codex/GPT-6 family).
// Non-sub2api upstreams, compact requests, non-OpenAI platforms, and other
// models are untouched so strict upstreams never receive unexpected body fields.
// Returns the (possibly updated) body and the injected key if injection occurred.
func maybeInjectSub2APIResponsesPromptCacheKey(
	c *gin.Context,
	account *Account,
	body []byte,
	explicitPromptCacheKey string,
) ([]byte, string) {
	if len(body) == 0 || account == nil || account.Platform != PlatformOpenAI || account.UsesOpenAICodexProtocol() || !isSub2APIUpstreamAccount(account) || isOpenAIResponsesCompactPath(c) {
		return body, ""
	}
	top := RequestBodyTop(c, body)
	if strings.TrimSpace(top.Get("prompt_cache_key").String()) != "" {
		return body, ""
	}
	model := strings.TrimSpace(top.Get("model").String())
	if !shouldAutoInjectPromptCacheKeyForCompat(model) {
		return body, ""
	}
	raw := resolveOpenAIAPIKeyAffinityRaw(c, body, explicitPromptCacheKey, true)
	if raw == "" {
		return body, ""
	}
	isolated := isolateOpenAISessionID(getAPIKeyIDFromContext(c), raw)
	if isolated == "" {
		return body, ""
	}
	updated, err := sjson.SetBytes(body, "prompt_cache_key", isolated)
	if err != nil {
		return body, ""
	}
	EvictStaleBodyTopSlots(c, updated)
	return updated, isolated
}

var anthropicOutboundExistingSessionHeaders = []string{
	claudeCodeSessionHeader,
	openCodeSessionIDHeader,
	"session_id",
	"session-id",
}

func trimUTF8BOMBytes(body []byte) []byte {
	if len(body) >= 3 && body[0] == 0xef && body[1] == 0xbb && body[2] == 0xbf {
		return body[3:]
	}
	return body
}

func anthropicBodyTop(c *gin.Context, body []byte) BodyTop {
	trimmed := trimUTF8BOMBytes(body)
	if len(trimmed) == 0 {
		return BodyTop{}
	}
	if len(trimmed) == len(body) {
		return RequestBodyTop(c, body)
	}
	return BodyTop{body: trimmed}
}

func hasValidAnthropicMetadataSessionID(c *gin.Context, body []byte) bool {
	trimmed := trimUTF8BOMBytes(body)
	if len(trimmed) == 0 || (!bytes.Contains(trimmed, []byte("metadata")) && !bytes.Contains(trimmed, []byte(`\u`))) {
		return false
	}
	rawUID := strings.TrimSpace(anthropicBodyTop(c, body).Get("metadata.user_id").String())
	if rawUID == "" {
		return false
	}
	parsed := ParseMetadataUserID(rawUID)
	return parsed != nil && parsed.SessionID != ""
}

// writeFirstAnthropicUserTextAnchor writes only the first user (or empty-role)
// message's text content into w, ignoring leading system/developer entries and
// stripping cache_control metadata. Returns true iff non-empty user text was
// written.
func writeFirstAnthropicUserTextAnchor(w *xxhashCountingWriter, messages gjson.Result) bool {
	if w == nil || !messages.IsArray() {
		return false
	}
	before := w.n
	foundUser := false
	messages.ForEach(func(_, msg gjson.Result) bool {
		role := strings.TrimSpace(msg.Get("role").String())
		if role == "user" || role == "" {
			writeSingleMessageTextFromRaw(w, msg)
			foundUser = true
			return false
		}
		return true
	})
	return foundUser && w.n > before
}

// deriveAnthropicAnchoredContentSessionSeed derives a deterministic session
// anchor from an Anthropic /v1/messages JSON body using only the stable
// conversation prefix (system text + first user message text). It uses
// RequestBodyTop / zero-copy gjson without re-running ParseGatewayRequest or
// rewriting [1m] model suffixes, strips UTF-8 BOM, ignores cache_control
// metadata, and requires a real non-empty first user message text anchor.
func deriveAnthropicAnchoredContentSessionSeed(c *gin.Context, body []byte) string {
	trimmed := trimUTF8BOMBytes(body)
	if len(trimmed) == 0 {
		return ""
	}
	top := anthropicBodyTop(c, body)
	messages := top.Get("messages")
	if !messages.IsArray() {
		return ""
	}
	var h xxhashCountingWriter
	h.h.Reset()
	if sys := top.Get("system"); sys.Exists() && len(sys.Raw) > 0 {
		writeTextFromSystemRaw(&h, []byte(sys.Raw))
	}
	h.writeString("|")
	if !writeFirstAnthropicUserTextAnchor(&h, messages) {
		return ""
	}
	return "anthropic_cs_" + strconv.FormatUint(h.h.Sum64(), 36)
}

func extractAnthropicSub2APISessionHeader(h http.Header) string {
	if h == nil {
		return ""
	}
	if raw := extractAnthropicSessionHeaderFromHTTP(h); raw != "" {
		return raw
	}
	for _, header := range explicitOpenAIHeaderSessionNames {
		if raw := sanitizeSessionID(h.Get(header)); raw != "" {
			return raw
		}
	}
	return ""
}

func resolveAnthropicSub2APIAffinityRaw(c *gin.Context, clientHeaders http.Header, body []byte) string {
	var src http.Header
	if c != nil && c.Request != nil {
		src = c.Request.Header
	} else {
		src = clientHeaders
	}
	if raw := extractAnthropicSub2APISessionHeader(src); raw != "" {
		return raw
	}
	return deriveAnthropicAnchoredContentSessionSeed(c, body)
}

// applyAnthropicSub2APIOutboundSessionHeaders propagates a tenant-isolated
// X-Session-Id affinity header on native Anthropic /v1/messages requests
// forwarded to sub2api API-Key relays (upstream_kind=sub2api).
//
// Non-sub2api upstreams (official Anthropic, Bedrock, Vertex, strict
// third-party relays, and OAuth/mimicry accounts) are completely untouched.
// Requests that already carry an outbound session header (e.g.
// X-Claude-Code-Session-Id) or a valid metadata.user_id session UUID are also
// left untouched so existing Claude Code identity and passthrough bodies are
// preserved verbatim.
func applyAnthropicSub2APIOutboundSessionHeaders(
	c *gin.Context,
	clientHeaders http.Header,
	account *Account,
	body []byte,
	headers http.Header,
) string {
	if account == nil || headers == nil || !isSub2APIUpstreamAccount(account) {
		return ""
	}
	for _, h := range anthropicOutboundExistingSessionHeaders {
		if existing := sanitizeSessionID(getHeaderRaw(headers, h)); existing != "" {
			return existing
		}
		if existing := sanitizeSessionID(getHeaderRaw(headers, strings.ToLower(h))); existing != "" {
			return existing
		}
	}
	if hasValidAnthropicMetadataSessionID(c, body) {
		return ""
	}
	if ov, ok := account.HeaderOverrideValue("session-id"); ok && sanitizeSessionID(ov) != "" {
		return ""
	}
	raw := resolveAnthropicSub2APIAffinityRaw(c, clientHeaders, body)
	if raw == "" {
		return ""
	}
	isolated := isolateOpenAISessionID(getAPIKeyIDFromContext(c), raw)
	if isolated == "" {
		return ""
	}
	setHeaderRaw(headers, openCodeSessionIDHeader, isolated)
	return isolated
}
