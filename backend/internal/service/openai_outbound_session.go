package service

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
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
