package service

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Upstreams built on new-api report prompt-cache writes per TTL bucket in
// response headers, and for the Anthropic protocol also inside
// usage.cache_creation. OpenAI Chat Completions and Responses usage objects
// have no such field, so a client reading a response body cannot tell how much
// was written to the 5m and 1h buckets even when the upstream knows.
//
// Conversely, some new-api relays strip Msh-Usage-Cache-Write-Tokens-* response
// headers on streaming /v1/messages even though the first SSE frame
// (message_start) already carries usage.cache_creation.
//
// These helpers bridge both directions additively: an existing usage split or
// upstream header is never overwritten, and absent/invalid inputs are no-ops.
const (
	mshCacheWrite5mHeader = "Msh-Usage-Cache-Write-Tokens-5m"
	mshCacheWrite1hHeader = "Msh-Usage-Cache-Write-Tokens-1h"
)

// ParseMSHCacheWriteBuckets reads the per-TTL prompt-cache write counts from
// upstream response headers. The second result is false when neither header is
// present, and also when a header that is present does not hold a non-negative
// integer: a split with one bucket silently read as zero would be worse than no
// split at all.
func ParseMSHCacheWriteBuckets(h http.Header) (fiveMinute, oneHour int, ok bool) {
	if h == nil {
		return 0, 0, false
	}
	// parse reports whether the header was there at all, and whether what it held
	// could be used.
	parse := func(name string) (value int, present, valid bool) {
		raw := strings.TrimSpace(h.Get(name))
		if raw == "" {
			return 0, false, false
		}
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return 0, true, false
		}
		return parsed, true, true
	}
	fiveMinute, fivePresent, fiveValid := parse(mshCacheWrite5mHeader)
	oneHour, onePresent, oneValid := parse(mshCacheWrite1hHeader)
	if !fivePresent && !onePresent {
		return 0, 0, false
	}
	if (fivePresent && !fiveValid) || (onePresent && !oneValid) {
		return 0, 0, false
	}
	return fiveMinute, oneHour, true
}

// parseCacheCreationBucketsFromUsageGJSON extracts valid non-negative 5m/1h
// counts from a usage object's cache_creation sub-object.
func parseCacheCreationBucketsFromUsageGJSON(usage gjson.Result) (fiveMinute, oneHour int, ok bool) {
	if !usage.IsObject() {
		return 0, 0, false
	}
	cc := usage.Get("cache_creation")
	if !cc.IsObject() {
		return 0, 0, false
	}
	parseField := func(name string) (value int, present, valid bool) {
		field := cc.Get(name)
		if !field.Exists() {
			return 0, false, false
		}
		if field.Type != gjson.Number {
			return 0, true, false
		}
		v := field.Int()
		if v < 0 || float64(v) != field.Float() {
			return 0, true, false
		}
		return int(v), true, true
	}
	fiveMinute, fivePresent, fiveValid := parseField("ephemeral_5m_input_tokens")
	oneHour, onePresent, oneValid := parseField("ephemeral_1h_input_tokens")
	if !fivePresent && !onePresent {
		return 0, 0, false
	}
	if (fivePresent && !fiveValid) || (onePresent && !oneValid) {
		return 0, 0, false
	}
	return fiveMinute, oneHour, true
}

// parseCacheCreationBucketsFromJSONBytes locates usage.cache_creation (or
// response.usage.cache_creation / message.usage.cache_creation) in a JSON
// document without full decoding.
func parseCacheCreationBucketsFromJSONBytes(body []byte) (fiveMinute, oneHour int, ok bool) {
	if len(body) == 0 || !bytes.Contains(body, []byte("cache_creation")) || !gjson.ValidBytes(body) {
		return 0, 0, false
	}
	root := gjson.ParseBytes(body)
	for _, path := range []string{"usage", "response.usage", "message.usage"} {
		if five, one, parsed := parseCacheCreationBucketsFromUsageGJSON(root.Get(path)); parsed {
			return five, one, true
		}
	}
	return 0, 0, false
}

// writeSyntheticMSHCacheWriteHeaders mirrors per-TTL cache_creation counts
// reported in a Kimi response body/message_start onto Msh-Usage-Cache-Write-*
// headers when the upstream relay omitted those headers (e.g. new-api on SSE).
// Upstream headers always take precedence; force-removed headers are respected.
func writeSyntheticMSHCacheWriteHeaders(
	dst http.Header,
	upstream http.Header,
	filter *responseheaders.CompiledHeaderFilter,
	fiveMinute, oneHour int,
) {
	if dst == nil || fiveMinute < 0 || oneHour < 0 {
		return
	}
	if upstream != nil {
		if strings.TrimSpace(upstream.Get(mshCacheWrite5mHeader)) != "" ||
			strings.TrimSpace(upstream.Get(mshCacheWrite1hHeader)) != "" {
			return
		}
	}
	if strings.TrimSpace(dst.Get(mshCacheWrite5mHeader)) != "" ||
		strings.TrimSpace(dst.Get(mshCacheWrite1hHeader)) != "" {
		return
	}
	if filter == nil || !filter.IsForceRemoved(mshCacheWrite5mHeader) {
		dst.Set(mshCacheWrite5mHeader, strconv.Itoa(fiveMinute))
	}
	if filter == nil || !filter.IsForceRemoved(mshCacheWrite1hHeader) {
		dst.Set(mshCacheWrite1hHeader, strconv.Itoa(oneHour))
	}
}

// applyMSHCacheWriteBucketsToOpenAIUsage fills missing 5m/1h cache-creation
// buckets from upstream MSH response headers without overriding an explicit
// split or an authoritative zero total already reported in the body.
func applyMSHCacheWriteBucketsToOpenAIUsage(usage *OpenAIUsage, h http.Header) {
	if usage == nil || usage.CacheCreationInputTokens <= 0 || usage.cacheCreationInputTokensZero ||
		usage.CacheCreation5mTokens > 0 || usage.CacheCreation1hTokens > 0 ||
		usage.cacheCreation5mTokensZero || usage.cacheCreation1hTokensZero {
		return
	}
	fiveMinute, oneHour, ok := ParseMSHCacheWriteBuckets(h)
	if !ok {
		return
	}
	usage.CacheCreation5mTokens = fiveMinute
	usage.CacheCreation1hTokens = oneHour
}

// applyMSHCacheWriteBucketsToClaudeUsage is the Anthropic counterpart for
// upstreams that emit MSH headers without usage.cache_creation in the body.
func applyMSHCacheWriteBucketsToClaudeUsage(usage *ClaudeUsage, h http.Header) {
	if usage == nil || usage.CacheCreationInputTokens <= 0 ||
		usage.CacheCreation5mTokens > 0 || usage.CacheCreation1hTokens > 0 {
		return
	}
	fiveMinute, oneHour, ok := ParseMSHCacheWriteBuckets(h)
	if !ok {
		return
	}
	usage.CacheCreation5mTokens = fiveMinute
	usage.CacheCreation1hTokens = oneHour
}

// cacheCreationBucketsJSON renders the object exactly as the Anthropic protocol
// reports it, both keys present so a reader never has to treat a missing key as
// zero.
func cacheCreationBucketsJSON(fiveMinute, oneHour int) []byte {
	return []byte(fmt.Sprintf(
		`{"ephemeral_5m_input_tokens":%d,"ephemeral_1h_input_tokens":%d}`,
		fiveMinute, oneHour,
	))
}

func injectCacheCreationAtUsagePathBytes(body []byte, usagePath string, fiveMinute, oneHour int) ([]byte, bool) {
	usage := gjson.GetBytes(body, usagePath)
	if !usage.IsObject() || usage.Get("cache_creation").IsObject() {
		return body, false
	}
	next, err := sjson.SetRawBytes(body, usagePath+".cache_creation", cacheCreationBucketsJSON(fiveMinute, oneHour))
	if err != nil {
		return body, false
	}
	return next, true
}

// InjectChatCompletionCacheCreation adds usage.cache_creation to a Chat
// Completions response body when the upstream reported the TTL buckets in
// headers but not in the body. It returns the input unchanged when there is
// nothing to add: no buckets in the headers, no usage object, or an existing
// cache_creation the upstream already wrote.
func InjectChatCompletionCacheCreation(body []byte, h http.Header) []byte {
	fiveMinute, oneHour, ok := ParseMSHCacheWriteBuckets(h)
	if !ok || len(body) == 0 {
		return body
	}
	next, _ := injectCacheCreationAtUsagePathBytes(body, "usage", fiveMinute, oneHour)
	return next
}

// InjectResponsesCacheCreation adds usage.cache_creation (or
// response.usage.cache_creation) to a Responses JSON response body when the
// upstream reported the TTL buckets in MSH headers but not in the body.
func InjectResponsesCacheCreation(body []byte, h http.Header) []byte {
	fiveMinute, oneHour, ok := ParseMSHCacheWriteBuckets(h)
	if !ok || len(body) == 0 {
		return body
	}
	return injectResponsesCacheCreationWithBuckets(body, fiveMinute, oneHour)
}

func injectResponsesCacheCreationWithBuckets(body []byte, fiveMinute, oneHour int) []byte {
	if len(body) == 0 || !bytes.Contains(body, []byte("usage")) || !gjson.ValidBytes(body) {
		return body
	}
	if next, changed := injectCacheCreationAtUsagePathBytes(body, "usage", fiveMinute, oneHour); changed {
		return next
	}
	if next, changed := injectCacheCreationAtUsagePathBytes(body, "response.usage", fiveMinute, oneHour); changed {
		return next
	}
	return body
}

// InjectResponsesCacheCreationIntoDataBytes is the streaming Responses payload
// counterpart: injects cache_creation into response.usage or usage on JSON
// payloads that carry a usage object without an existing cache_creation.
func InjectResponsesCacheCreationIntoDataBytes(data []byte, fiveMinute, oneHour int) ([]byte, bool) {
	if len(data) == 0 || !bytes.Contains(data, []byte("usage")) || !gjson.ValidBytes(data) {
		return data, false
	}
	if next, changed := injectCacheCreationAtUsagePathBytes(data, "response.usage", fiveMinute, oneHour); changed {
		return next, true
	}
	if next, changed := injectCacheCreationAtUsagePathBytes(data, "usage", fiveMinute, oneHour); changed {
		return next, true
	}
	return data, false
}

// InjectAnthropicMessageStartCacheCreationIntoDataBytes adds
// message.usage.cache_creation to a streaming Anthropic message_start payload
// when upstream reported per-TTL buckets in MSH headers without body details.
func InjectAnthropicMessageStartCacheCreationIntoDataBytes(data []byte, fiveMinute, oneHour int) ([]byte, bool) {
	if len(data) == 0 || !bytes.Contains(data, []byte("usage")) || !gjson.ValidBytes(data) {
		return data, false
	}
	return injectCacheCreationAtUsagePathBytes(data, "message.usage", fiveMinute, oneHour)
}

// InjectChatCompletionCacheCreationIntoSSELine is the streaming counterpart: one
// `data: {...}` line at a time. Lines that are not data lines, carry no usage,
// or already have cache_creation are returned untouched.
func InjectChatCompletionCacheCreationIntoSSELine(line string, fiveMinute, oneHour int) string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return line
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" || !jsonMayContainText(payload, "usage") || !gjson.Valid(payload) {
		return line
	}
	if !gjson.Get(payload, "usage").IsObject() || gjson.Get(payload, "usage.cache_creation").IsObject() {
		return line
	}
	next, err := sjson.SetRaw(payload, "usage.cache_creation", string(cacheCreationBucketsJSON(fiveMinute, oneHour)))
	if err != nil {
		return line
	}
	// Keep whatever the upstream put between "data:" and the JSON (usually one space).
	prefix := line[:strings.Index(line, "data:")+len("data:")]
	separator := line[len(prefix) : len(line)-len(strings.TrimLeft(line[len(prefix):], " \t"))]
	return prefix + separator + next
}

// InjectResponsesCacheCreationIntoSSELine injects usage.cache_creation (or
// response.usage.cache_creation) into one Responses SSE `data: {...}` line.
func InjectResponsesCacheCreationIntoSSELine(line string, fiveMinute, oneHour int) string {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "data:") {
		return line
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" || !jsonMayContainText(payload, "usage") {
		return line
	}
	nextBytes, changed := InjectResponsesCacheCreationIntoDataBytes([]byte(payload), fiveMinute, oneHour)
	if !changed {
		return line
	}
	prefix := line[:strings.Index(line, "data:")+len("data:")]
	separator := line[len(prefix) : len(line)-len(strings.TrimLeft(line[len(prefix):], " \t"))]
	return prefix + separator + string(nextBytes)
}

// normalizeKimiAnthropicCacheControl adapts Anthropic /v1/messages cache TTL
// settings for Kimi's native Anthropic endpoint, which honors only top-level
// cache_control (5m or 1h) and ignores block-level cache_control or
// prompt_cache_options.
//
// Behavior:
//   - If top-level cache_control already exists: ensures type="ephemeral" when
//     only ttl is provided (Kimi docs allow {"ttl":"1h"}), and drops any
//     redundant prompt_cache_options.
//   - Else if prompt_cache_options.ttl is "5m" or "1h": promotes it to
//     top-level cache_control={"type":"ephemeral","ttl":...} and removes
//     prompt_cache_options.
//   - Else if any block-level cache_control (system/tools/messages) requests
//     ttl="1h": promotes top-level cache_control={"type":"ephemeral","ttl":"1h"}.
//   - Otherwise returns body untouched.
func normalizeKimiAnthropicCacheControl(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	hasPromptCacheOpts := bytes.Contains(body, []byte("prompt_cache_options"))
	hasCacheControl := bytes.Contains(body, []byte("cache_control"))
	if !hasPromptCacheOpts && !hasCacheControl {
		return body
	}
	if !gjson.ValidBytes(body) {
		return body
	}

	view := jsonView(body)
	topCC := gjson.Get(view, "cache_control")
	out := body
	if topCC.IsObject() {
		ttl := normalizeKimiCacheTTL(topCC.Get("ttl").String())
		if ttl != "" && strings.TrimSpace(topCC.Get("type").String()) == "" {
			if next, err := sjson.SetBytes(out, "cache_control.type", "ephemeral"); err == nil {
				out = next
			}
		}
		if hasPromptCacheOpts && gjson.Get(jsonView(out), "prompt_cache_options").Exists() {
			if next, err := sjson.DeleteBytes(out, "prompt_cache_options"); err == nil {
				out = next
			}
		}
		return out
	}

	if hasPromptCacheOpts {
		opts := gjson.Get(view, "prompt_cache_options")
		if opts.IsObject() {
			if ttl := normalizeKimiCacheTTL(opts.Get("ttl").String()); ttl != "" {
				if next, err := sjson.SetRawBytes(out, "cache_control", []byte(`{"type":"ephemeral","ttl":"`+ttl+`"}`)); err == nil {
					out = next
				}
				if next, err := sjson.DeleteBytes(out, "prompt_cache_options"); err == nil {
					out = next
				}
				return out
			}
		}
	}

	if hasCacheControl && bytes.Contains(body, []byte(`"`+cacheTTLTarget1h+`"`)) && anthropicBodyHasBlockLevel1hTTL(view) {
		if next, err := sjson.SetRawBytes(out, "cache_control", []byte(`{"type":"ephemeral","ttl":"1h"}`)); err == nil {
			out = next
		}
	}
	return out
}

func normalizeKimiCacheTTL(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "5m":
		return "5m"
	case "1h":
		return "1h"
	default:
		return ""
	}
}

func anthropicBodyHasBlockLevel1hTTL(view string) bool {
	is1h := func(cc gjson.Result) bool {
		return cc.IsObject() && normalizeKimiCacheTTL(cc.Get("ttl").String()) == "1h"
	}
	found := false
	for _, field := range []string{"system", "tools"} {
		arr := gjson.Get(view, field)
		if !arr.IsArray() {
			continue
		}
		arr.ForEach(func(_, item gjson.Result) bool {
			if is1h(item.Get("cache_control")) {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	if msgs := gjson.Get(view, "messages"); msgs.IsArray() {
		msgs.ForEach(func(_, msg gjson.Result) bool {
			content := msg.Get("content")
			if !content.IsArray() {
				return true
			}
			content.ForEach(func(_, block gjson.Result) bool {
				if is1h(block.Get("cache_control")) {
					found = true
					return false
				}
				return true
			})
			return !found
		})
	}
	return found
}
