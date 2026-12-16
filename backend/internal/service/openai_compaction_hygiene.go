package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAISyntheticCompactionPrefixS2C2 = "s2c2."
	openAISyntheticCompactionPrefixOCX1 = "ocx1:"

	openAISyntheticCompactionLogWindow = time.Minute

	// Strict size bounds for reactive cross-vendor synthetic compaction recovery
	// (only invoked after upstream rejects with invalid_encrypted_content).
	maxSyntheticCompactionRawBytes        = 256 << 10 // 256 KiB encoded string
	maxSyntheticCompactionCompressedBytes = 192 << 10 // 192 KiB decoded base64 gzip bytes
	maxSyntheticCompactionDecodedBytes    = 128 << 10 // 128 KiB gunzipped / plaintext bytes
	maxSyntheticCompactionSummaryBytes    = 64 << 10  // 64 KiB recovered summary text

	openAISyntheticCompactionRecoveryHeader = "[Compacted conversation summary]\n"
)

var (
	openAICompactionNeedle     = []byte("compaction")
	openAIMetadataNeedle       = []byte("metadata")
	openAIUnicodeEscapeNeedle  = []byte(`\u`)
	openAISyntheticS2C2Needle  = []byte(openAISyntheticCompactionPrefixS2C2)
	openAISyntheticOCX1Needle  = []byte(openAISyntheticCompactionPrefixOCX1)
	openAICompactionDropFields = [...]string{
		"internal_chat_message_metadata_passthrough",
		"metadata",
	}
)

type openAISyntheticCompactionMatch struct {
	Prefix       string
	ItemID       string
	EncryptedLen int
}

func isOpenAICompactionInspectableEventType(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "",
		"response.output_item.added",
		"response.output_item.done",
		"response.completed",
		"response.done",
		"response.incomplete":
		return true
	default:
		return false
	}
}

// detectOpenAISyntheticCompactionPrefix identifies known third-party relay
// synthetic compaction formats ("s2c2." gzipped-JSON and "ocx1:" base64
// markdown). Official OpenAI Fernet payloads ("gAAAAAB...") and arbitrary
// opaque strings return ("", false) to prevent false positives.
func detectOpenAISyntheticCompactionPrefix(encryptedContent string) (string, bool) {
	trimmed := strings.TrimSpace(encryptedContent)
	if strings.HasPrefix(trimmed, openAISyntheticCompactionPrefixS2C2) {
		return openAISyntheticCompactionPrefixS2C2, true
	}
	if strings.HasPrefix(trimmed, openAISyntheticCompactionPrefixOCX1) {
		return openAISyntheticCompactionPrefixOCX1, true
	}
	return "", false
}

func sanitizeOpenAICompactionItemAtPath(out []byte, item gjson.Result, pathPrefix string) ([]byte, bool) {
	if !item.IsObject() || !isResponsesCompactionItemType(item.Get("type").String()) {
		return out, false
	}
	changed := false
	for _, field := range openAICompactionDropFields {
		if !item.Get(field).Exists() {
			continue
		}
		next, err := sjson.DeleteBytes(out, pathPrefix+"."+field)
		if err != nil {
			continue
		}
		out = next
		changed = true
	}
	return out, changed
}

// sanitizeOpenAICompactionSSEDataForClient strips leaked internal metadata
// fields (internal_chat_message_metadata_passthrough, metadata) from outbound
// compaction/compaction_summary items in SSE/WS Responses event payloads.
// Non-compaction frames return (data, false) with zero allocations.
func sanitizeOpenAICompactionSSEDataForClient(data []byte, eventType string) ([]byte, bool) {
	if len(data) == 0 || !isOpenAICompactionInspectableEventType(eventType) {
		return data, false
	}
	if !bytes.Contains(data, openAICompactionNeedle) && !bytes.Contains(data, openAIUnicodeEscapeNeedle) {
		return data, false
	}
	if !bytes.Contains(data, openAIMetadataNeedle) && !bytes.Contains(data, openAIUnicodeEscapeNeedle) {
		return data, false
	}
	if !gjson.ValidBytes(data) {
		return data, false
	}
	root := gjson.Parse(jsonView(data))
	if !root.IsObject() {
		return data, false
	}
	effectiveType := strings.TrimSpace(eventType)
	if effectiveType == "" {
		effectiveType = strings.TrimSpace(root.Get("type").String())
	}
	out := data
	changed := false

	if effectiveType == "" || effectiveType == "response.output_item.added" || effectiveType == "response.output_item.done" {
		if item := root.Get("item"); item.IsObject() {
			if next, ok := sanitizeOpenAICompactionItemAtPath(out, item, "item"); ok {
				out = next
				changed = true
			}
		}
	}
	if effectiveType == "" || effectiveType == "response.completed" || effectiveType == "response.done" || effectiveType == "response.incomplete" {
		if output := root.Get("response.output"); output.IsArray() {
			idx := 0
			output.ForEach(func(_, item gjson.Result) bool {
				if next, ok := sanitizeOpenAICompactionItemAtPath(out, item, "response.output."+strconv.Itoa(idx)); ok {
					out = next
					changed = true
				}
				idx++
				return true
			})
		}
	}
	if !changed {
		return data, false
	}
	return out, true
}

// sanitizeOpenAICompactionResponseJSONForClient strips leaked internal metadata
// fields from compaction/compaction_summary items inside a unary Responses or
// /responses/compact JSON payload.
func sanitizeOpenAICompactionResponseJSONForClient(body []byte) ([]byte, bool) {
	if len(body) == 0 {
		return body, false
	}
	if !bytes.Contains(body, openAICompactionNeedle) && !bytes.Contains(body, openAIUnicodeEscapeNeedle) {
		return body, false
	}
	if !bytes.Contains(body, openAIMetadataNeedle) && !bytes.Contains(body, openAIUnicodeEscapeNeedle) {
		return body, false
	}
	if !gjson.ValidBytes(body) {
		return body, false
	}
	root := gjson.Parse(jsonView(body))
	if !root.IsObject() {
		return body, false
	}
	out := body
	changed := false

	if output := root.Get("output"); output.IsArray() {
		idx := 0
		output.ForEach(func(_, item gjson.Result) bool {
			if next, ok := sanitizeOpenAICompactionItemAtPath(out, item, "output."+strconv.Itoa(idx)); ok {
				out = next
				changed = true
			}
			idx++
			return true
		})
	}
	if output := root.Get("response.output"); output.IsArray() {
		idx := 0
		output.ForEach(func(_, item gjson.Result) bool {
			if next, ok := sanitizeOpenAICompactionItemAtPath(out, item, "response.output."+strconv.Itoa(idx)); ok {
				out = next
				changed = true
			}
			idx++
			return true
		})
	}
	if !changed {
		return body, false
	}
	return out, true
}

// sanitizeOpenAICompactionSSEBodyForClient sanitizes compaction metadata across
// raw buffered SSE text when SSE-to-JSON falls back to returning SSE verbatim.
func sanitizeOpenAICompactionSSEBodyForClient(body []byte) ([]byte, bool) {
	if len(body) == 0 {
		return body, false
	}
	if !bytes.Contains(body, openAICompactionNeedle) && !bytes.Contains(body, openAIUnicodeEscapeNeedle) {
		return body, false
	}
	if !bytes.Contains(body, openAIMetadataNeedle) && !bytes.Contains(body, openAIUnicodeEscapeNeedle) {
		return body, false
	}
	lines := bytes.Split(body, []byte("\n"))
	changed := false
	pendingEvent := ""
	for i, rawLine := range lines {
		lineNoCR := bytes.TrimRight(rawLine, "\r")
		hasCR := len(lineNoCR) < len(rawLine)
		if ev, ok := extractOpenAISSEEventLine(string(lineNoCR)); ok {
			pendingEvent = ev
			continue
		}
		if len(bytes.TrimSpace(lineNoCR)) == 0 {
			pendingEvent = ""
			continue
		}
		dataStr, ok := extractOpenAISSEDataLine(string(lineNoCR))
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(dataStr)
		if trimmed == "" || trimmed == "[DONE]" {
			continue
		}
		sanitized, okSanitized := sanitizeOpenAICompactionSSEDataForClient([]byte(trimmed), pendingEvent)
		if !okSanitized {
			continue
		}
		rebuilt := make([]byte, 0, len("data: ")+len(sanitized)+1)
		rebuilt = append(rebuilt, "data: "...)
		rebuilt = append(rebuilt, sanitized...)
		if hasCR {
			rebuilt = append(rebuilt, '\r')
		}
		lines[i] = rebuilt
		changed = true
	}
	if !changed {
		return body, false
	}
	return bytes.Join(lines, []byte("\n")), true
}

// sanitizeOpenAICompactionInputMetadataBodyCtx strips leaked internal metadata
// fields (internal_chat_message_metadata_passthrough, metadata) specifically
// from inbound compaction/compaction_summary items on OpenAI Responses bodies.
// Non-compaction bodies return (body, false, nil) with zero allocations.
func sanitizeOpenAICompactionInputMetadataBodyCtx(c *gin.Context, body []byte) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	if !bytes.Contains(body, openAICompactionNeedle) && !bytes.Contains(body, openAIUnicodeEscapeNeedle) {
		return body, false, nil
	}
	if !bytes.Contains(body, openAIMetadataNeedle) && !bytes.Contains(body, openAIUnicodeEscapeNeedle) {
		return body, false, nil
	}
	input := resolveOrLocalBodyTop(c, body).Get("input")
	if !input.IsArray() {
		return body, false, nil
	}
	normalized := body
	changed := false
	idx := 0
	var deleteErr error
	input.ForEach(func(_, item gjson.Result) bool {
		if item.IsObject() && isResponsesCompactionItemType(item.Get("type").String()) {
			for _, field := range openAICompactionDropFields {
				if !item.Get(field).Exists() {
					continue
				}
				next, err := sjson.DeleteBytes(normalized, "input."+strconv.Itoa(idx)+"."+field)
				if err != nil {
					deleteErr = fmt.Errorf("normalize compaction input %s: %w", field, err)
					return false
				}
				normalized = next
				changed = true
			}
		}
		idx++
		return true
	})
	if deleteErr != nil {
		return body, false, deleteErr
	}
	if !changed {
		return body, false, nil
	}
	return normalized, true, nil
}

func matchOpenAISyntheticCompactionItem(item gjson.Result) (openAISyntheticCompactionMatch, bool) {
	if !item.IsObject() || !isResponsesCompactionItemType(item.Get("type").String()) {
		return openAISyntheticCompactionMatch{}, false
	}
	encRes := item.Get("encrypted_content")
	if encRes.Type != gjson.String {
		return openAISyntheticCompactionMatch{}, false
	}
	enc := encRes.String()
	prefix, ok := detectOpenAISyntheticCompactionPrefix(enc)
	if !ok {
		return openAISyntheticCompactionMatch{}, false
	}
	return openAISyntheticCompactionMatch{
		Prefix:       prefix,
		ItemID:       strings.Clone(strings.TrimSpace(item.Get("id").String())),
		EncryptedLen: len(enc),
	}, true
}

func bodyMayContainSyntheticCompaction(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if !bytes.Contains(data, openAICompactionNeedle) && !bytes.Contains(data, openAIUnicodeEscapeNeedle) {
		return false
	}
	return bytes.Contains(data, openAISyntheticS2C2Needle) ||
		bytes.Contains(data, openAISyntheticOCX1Needle) ||
		bytes.Contains(data, openAIUnicodeEscapeNeedle)
}

func inspectOpenAISyntheticCompactionInSSEFrame(data []byte, eventType string) (openAISyntheticCompactionMatch, bool) {
	if !isOpenAICompactionInspectableEventType(eventType) || !bodyMayContainSyntheticCompaction(data) {
		return openAISyntheticCompactionMatch{}, false
	}
	if !gjson.ValidBytes(data) {
		return openAISyntheticCompactionMatch{}, false
	}
	root := gjson.Parse(jsonView(data))
	if !root.IsObject() {
		return openAISyntheticCompactionMatch{}, false
	}
	if item := root.Get("item"); item.IsObject() {
		if match, ok := matchOpenAISyntheticCompactionItem(item); ok {
			return match, true
		}
	}
	if output := root.Get("response.output"); output.IsArray() {
		var matched openAISyntheticCompactionMatch
		found := false
		output.ForEach(func(_, item gjson.Result) bool {
			if m, ok := matchOpenAISyntheticCompactionItem(item); ok {
				matched = m
				found = true
				return false
			}
			return true
		})
		if found {
			return matched, true
		}
	}
	return openAISyntheticCompactionMatch{}, false
}

func inspectOpenAISyntheticCompactionInJSON(body []byte) (openAISyntheticCompactionMatch, bool) {
	if !bodyMayContainSyntheticCompaction(body) || !gjson.ValidBytes(body) {
		return openAISyntheticCompactionMatch{}, false
	}
	root := gjson.Parse(jsonView(body))
	if !root.IsObject() {
		return openAISyntheticCompactionMatch{}, false
	}
	for _, path := range []string{"output", "response.output"} {
		if output := root.Get(path); output.IsArray() {
			var matched openAISyntheticCompactionMatch
			found := false
			output.ForEach(func(_, item gjson.Result) bool {
				if m, ok := matchOpenAISyntheticCompactionItem(item); ok {
					matched = m
					found = true
					return false
				}
				return true
			})
			if found {
				return matched, true
			}
		}
	}
	return openAISyntheticCompactionMatch{}, false
}

func inspectOpenAISyntheticCompactionInCompactProbeBody(body []byte) (openAISyntheticCompactionMatch, bool) {
	if !bodyMayContainSyntheticCompaction(body) {
		return openAISyntheticCompactionMatch{}, false
	}
	if match, ok := inspectOpenAISyntheticCompactionInJSON(body); ok {
		return match, true
	}
	bodyText := string(body)
	if rawItem, found := findRawCompactionItemFromSSE(bodyText); found {
		if match, ok := matchOpenAISyntheticCompactionItem(gjson.ParseBytes(rawItem)); ok {
			return match, true
		}
	}
	if finalResponse, ok := extractCodexFinalResponse(bodyText); ok {
		if match, matched := inspectOpenAISyntheticCompactionInJSON(finalResponse); matched {
			return match, true
		}
	}
	return openAISyntheticCompactionMatch{}, false
}

func (s *OpenAIGatewayService) observeOpenAICompactionSSEFrame(
	ctx context.Context,
	account *Account,
	requestedModel string,
	upstreamModel string,
	eventType string,
	data []byte,
) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	match, ok := inspectOpenAISyntheticCompactionInSSEFrame(data, eventType)
	if !ok {
		return
	}
	s.RecordOpenAISyntheticCompaction(ctx, account, requestedModel, upstreamModel, match)
}

func (s *OpenAIGatewayService) observeOpenAICompactionResponseJSON(
	ctx context.Context,
	account *Account,
	requestedModel string,
	upstreamModel string,
	body []byte,
) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	match, ok := inspectOpenAISyntheticCompactionInJSON(body)
	if !ok {
		return
	}
	s.RecordOpenAISyntheticCompaction(ctx, account, requestedModel, upstreamModel, match)
}

func (s *OpenAIGatewayService) observeOpenAICompactionSSEBody(
	ctx context.Context,
	account *Account,
	requestedModel string,
	upstreamModel string,
	body []byte,
) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	match, ok := inspectOpenAISyntheticCompactionInCompactProbeBody(body)
	if !ok {
		return
	}
	s.RecordOpenAISyntheticCompaction(ctx, account, requestedModel, upstreamModel, match)
}

// RecordOpenAISyntheticCompaction marks OpenAISIWCCapabilityNativeCompaction on
// account when an upstream emits a synthetic compaction format ("s2c2." or
// "ocx1:") so subsequent explicit compact requests prefer clean native accounts
// (while failing open if every account in the group has the bit set).
func (s *OpenAIGatewayService) RecordOpenAISyntheticCompaction(
	ctx context.Context,
	account *Account,
	requestedModel string,
	upstreamModel string,
	match openAISyntheticCompactionMatch,
) {
	if s == nil || account == nil || account.ID <= 0 || account.Platform != PlatformOpenAI {
		return
	}
	autoDetect := s.isOpenAICapabilityAutoDetectEnabled(ctx)
	cache := s.getOpenAISIWCCapabilityCache()
	now := time.Now()
	merged, shouldSync, shouldLog := cache.recordSyntheticCompaction(account.ID, autoDetect, now, openAISyntheticCompactionLogWindow)
	if shouldLog {
		slog.Warn("openai_compaction_synthetic_detected",
			"account_id", account.ID,
			"prefix", match.Prefix,
			"requested_model", strings.TrimSpace(requestedModel),
			"upstream_model", strings.TrimSpace(upstreamModel),
			"item_id", match.ItemID,
			"encrypted_len", match.EncryptedLen,
			"auto_avoid_enabled", autoDetect,
			"merged", merged.String(),
			"ttl", cache.ttl.String(),
		)
	}
	if !autoDetect || !shouldSync {
		return
	}
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		accountID := account.ID
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(merged), ttl)
		}
		if s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "set_synthetic_compaction_cap", writeFn) != nil {
			_ = writeFn(context.Background())
		}
	}
}

// ClearOpenAISyntheticCompaction clears OpenAISIWCCapabilityNativeCompaction in
// local memory and Redis after an explicit compact probe confirms native output.
func (s *OpenAIGatewayService) ClearOpenAISyntheticCompaction(ctx context.Context, accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	cache := s.getOpenAISIWCCapabilityCache()
	remaining, _ := cache.clearBits(accountID, OpenAISIWCCapabilityNativeCompaction, time.Now())
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openAISIWCCapabilityRedisOpTimeout)
		defer cancel()
		if rawMask, found, err := redisCache.GetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID); err == nil && found {
			redisRemaining := OpenAISIWCCapabilityMask(rawMask) &^ OpenAISIWCCapabilityNativeCompaction
			if redisRemaining == 0 {
				_ = redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
			} else {
				_ = redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(redisRemaining), cache.ttl)
			}
			return
		}
		if remaining == 0 {
			_ = redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
		} else {
			_ = redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(remaining), cache.ttl)
		}
	}
}

// decodeOpenAISyntheticCompactionSummary safely decodes known synthetic relay
// compaction payloads ("s2c2." gzipped JSON and "ocx1:" base64 markdown) under
// strict compressed/decompressed size bounds so reactive invalid_encrypted_content
// recovery can preserve conversation context instead of dropping history.
func decodeOpenAISyntheticCompactionSummary(encrypted string) (string, bool) {
	trimmed := strings.TrimSpace(encrypted)
	if len(trimmed) == 0 || len(trimmed) > maxSyntheticCompactionRawBytes {
		return "", false
	}
	prefix, ok := detectOpenAISyntheticCompactionPrefix(trimmed)
	if !ok {
		return "", false
	}
	payload := strings.TrimSpace(trimmed[len(prefix):])
	if payload == "" {
		return "", false
	}
	switch prefix {
	case openAISyntheticCompactionPrefixS2C2:
		compressed, ok := decodeBoundedBase64(payload, maxSyntheticCompactionCompressedBytes)
		if !ok || len(compressed) == 0 {
			return "", false
		}
		gz, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return "", false
		}
		defer func() { _ = gz.Close() }()
		decompressed, err := io.ReadAll(io.LimitReader(gz, maxSyntheticCompactionDecodedBytes+1))
		if err != nil || len(decompressed) == 0 || len(decompressed) > maxSyntheticCompactionDecodedBytes {
			return "", false
		}
		if !gjson.ValidBytes(decompressed) {
			return "", false
		}
		root := gjson.ParseBytes(decompressed)
		if !root.IsObject() {
			return "", false
		}
		rawSummary := ""
		if res := root.Get("summary"); res.Type == gjson.String {
			rawSummary = res.String()
		} else if res := root.Get("text"); res.Type == gjson.String {
			rawSummary = res.String()
		}
		return sanitizeRecoveredCompactionSummary(rawSummary)

	case openAISyntheticCompactionPrefixOCX1:
		decoded, ok := decodeBoundedBase64(payload, maxSyntheticCompactionDecodedBytes)
		if !ok || len(decoded) == 0 || !utf8.Valid(decoded) {
			return "", false
		}
		trimmedBytes := bytes.TrimSpace(decoded)
		if len(trimmedBytes) > 0 && trimmedBytes[0] == '{' && gjson.ValidBytes(trimmedBytes) {
			if res := gjson.GetBytes(trimmedBytes, "summary"); res.Type == gjson.String {
				if summary, ok := sanitizeRecoveredCompactionSummary(res.String()); ok {
					return summary, true
				}
			}
		}
		return sanitizeRecoveredCompactionSummary(string(decoded))
	default:
		return "", false
	}
}

func decodeBoundedBase64(raw string, maxDecodedBytes int) ([]byte, bool) {
	cleaned := strings.TrimRight(strings.TrimSpace(raw), "=")
	if cleaned == "" {
		return nil, false
	}
	if strings.ContainsAny(cleaned, " \t\r\n") {
		cleaned = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, cleaned)
		cleaned = strings.TrimRight(cleaned, "=")
		if cleaned == "" {
			return nil, false
		}
	}
	enc := base64.RawStdEncoding
	if strings.ContainsAny(cleaned, "-_") {
		enc = base64.RawURLEncoding
	}
	if enc.DecodedLen(len(cleaned)) > maxDecodedBytes+3 {
		return nil, false
	}
	decoded, err := enc.DecodeString(cleaned)
	if err != nil {
		// Fall back between standard and URL-safe alphabet when payload uses
		// characters unique to the other alphabet without padding.
		alt := base64.RawURLEncoding
		if enc == base64.RawURLEncoding {
			alt = base64.RawStdEncoding
		}
		decoded, err = alt.DecodeString(cleaned)
		if err != nil {
			return nil, false
		}
	}
	if len(decoded) > maxDecodedBytes {
		return nil, false
	}
	return decoded, true
}

func sanitizeRecoveredCompactionSummary(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	valid := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(min(len(valid), maxSyntheticCompactionSummaryBytes))
	for _, r := range valid {
		if r == 0 || (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > maxSyntheticCompactionSummaryBytes {
			break
		}
		_, _ = b.WriteRune(r)
	}
	cleaned := strings.TrimSpace(b.String())
	if cleaned == "" {
		return "", false
	}
	return cleaned, true
}

func buildOpenAISyntheticCompactionRecoveryItem(summary string) map[string]any {
	return map[string]any{
		"type": "message",
		"role": "assistant",
		"content": []any{
			map[string]any{
				"type": "output_text",
				"text": openAISyntheticCompactionRecoveryHeader + summary,
			},
		},
	}
}
