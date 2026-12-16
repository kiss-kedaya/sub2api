package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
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
	maxSyntheticCompactionRawBytes         = 256 << 10 // 256 KiB encoded string
	maxSyntheticCompactionCompressedBytes  = 192 << 10 // 192 KiB decoded base64 gzip bytes
	maxSyntheticCompactionDecodedBytes     = 128 << 10 // 128 KiB gunzipped / plaintext bytes
	maxSyntheticCompactionSummaryBytes     = 64 << 10  // 64 KiB recovered summary text
	maxSyntheticCompactionRecoveryItemsReq = 4         // max synthetic decode attempts per request
	maxSyntheticCompactionRecoveryBytesReq = 256 << 10 // max cumulative decoded bytes per request
	syntheticCompactionInitialReadBufBytes = 4 << 10   // initial read buffer for bounded gunzip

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

func isOpenAICompactionSanitizableEventType(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "",
		"response.output_item.added",
		"response.output_item.done",
		"response.completed",
		"response.done",
		"response.incomplete",
		"response.cancelled",
		"response.canceled":
		return true
	default:
		return false
	}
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

type jsonByteSpanReplacement struct {
	start int
	end   int
	data  []byte
}

func resolveGJSONRawSpan(body []byte, containerOffset int, res gjson.Result) (int, int, bool) {
	rawLen := len(res.Raw)
	if rawLen == 0 {
		return 0, 0, false
	}
	if res.Index >= 0 && res.Index+rawLen <= len(body) && string(body[res.Index:res.Index+rawLen]) == res.Raw {
		return res.Index, res.Index + rawLen, true
	}
	if containerOffset > 0 {
		abs := containerOffset + res.Index
		if abs >= 0 && abs+rawLen <= len(body) && string(body[abs:abs+rawLen]) == res.Raw {
			return abs, abs + rawLen, true
		}
	}
	return 0, 0, false
}

// rewriteJSONArrayItemsSinglePass applies transform to each element of a JSON
// array inside body and splices all modified element spans in one O(len(body))
// pass instead of rewriting the full body per field.
func rewriteJSONArrayItemsSinglePass(
	body []byte,
	arr gjson.Result,
	transform func(item gjson.Result) ([]byte, bool, error),
) ([]byte, bool, error) {
	if !arr.IsArray() {
		return body, false, nil
	}
	arrStart, _, arrOK := resolveGJSONRawSpan(body, 0, arr)
	var replacements []jsonByteSpanReplacement
	var transformErr error
	spanBroken := false

	arr.ForEach(func(_, item gjson.Result) bool {
		nextBytes, changed, err := transform(item)
		if err != nil {
			transformErr = err
			return false
		}
		if !changed {
			return true
		}
		if !arrOK {
			spanBroken = true
			return false
		}
		start, end, ok := resolveGJSONRawSpan(body, arrStart, item)
		if !ok {
			spanBroken = true
			return false
		}
		if len(replacements) > 0 && start < replacements[len(replacements)-1].end {
			spanBroken = true
			return false
		}
		replacements = append(replacements, jsonByteSpanReplacement{
			start: start,
			end:   end,
			data:  nextBytes,
		})
		return true
	})
	if transformErr != nil {
		return body, false, transformErr
	}
	if spanBroken {
		// Defensive fallback: rebuild only the array once if gjson did not
		// report raw spans (never hits on standard parsed byte slices).
		var arrBuf bytes.Buffer
		_ = arrBuf.WriteByte('[')
		idx := 0
		changedAny := false
		arr.ForEach(func(_, item gjson.Result) bool {
			if idx > 0 {
				_ = arrBuf.WriteByte(',')
			}
			idx++
			nextBytes, changed, err := transform(item)
			if err != nil {
				transformErr = err
				return false
			}
			if changed {
				changedAny = true
				_, _ = arrBuf.Write(nextBytes)
			} else {
				_, _ = arrBuf.WriteString(item.Raw)
			}
			return true
		})
		if transformErr != nil {
			return body, false, transformErr
		}
		if !changedAny {
			return body, false, nil
		}
		_ = arrBuf.WriteByte(']')
		if arrOK {
			arrEnd := arrStart + len(arr.Raw)
			out := make([]byte, 0, len(body)-(arrEnd-arrStart)+arrBuf.Len())
			out = append(out, body[:arrStart]...)
			out = append(out, arrBuf.Bytes()...)
			out = append(out, body[arrEnd:]...)
			return out, true, nil
		}
		return body, false, nil
	}
	if len(replacements) == 0 {
		return body, false, nil
	}
	totalLen := len(body)
	for _, r := range replacements {
		totalLen += len(r.data) - (r.end - r.start)
	}
	if totalLen < 0 {
		totalLen = len(body)
	}
	out := make([]byte, 0, totalLen)
	cursor := 0
	for _, r := range replacements {
		out = append(out, body[cursor:r.start]...)
		out = append(out, r.data...)
		cursor = r.end
	}
	out = append(out, body[cursor:]...)
	return out, true, nil
}

// sanitizeJSONItemFields deletes the requested fields from a single JSON object
// item slice (preserving untouched fields and handling \u-escaped keys).
func sanitizeJSONItemFields(item gjson.Result, fields ...string) ([]byte, bool, error) {
	if !item.IsObject() {
		return nil, false, nil
	}
	var toDelete []string
	for _, field := range fields {
		if item.Get(field).Exists() {
			toDelete = append(toDelete, field)
		}
	}
	if len(toDelete) == 0 {
		return nil, false, nil
	}
	cleaned := []byte(item.Raw)
	changed := false
	for _, field := range toDelete {
		next, err := sjson.DeleteBytes(cleaned, field)
		if err != nil {
			return nil, false, err
		}
		cleaned = next
		changed = true
	}
	return cleaned, changed, nil
}

func sanitizeOpenAICompactionObjectItem(item gjson.Result) ([]byte, bool, error) {
	if !item.IsObject() || !isResponsesCompactionItemType(item.Get("type").String()) {
		return nil, false, nil
	}
	return sanitizeJSONItemFields(item, openAICompactionDropFields[:]...)
}

// sanitizeOpenAICompactionSSEDataForClient strips leaked internal metadata
// fields (internal_chat_message_metadata_passthrough, metadata) from outbound
// compaction/compaction_summary items in SSE/WS Responses event payloads.
// Non-compaction frames return (data, false) with zero allocations.
func sanitizeOpenAICompactionSSEDataForClient(data []byte, eventType string) ([]byte, bool) {
	if len(data) == 0 || !isOpenAICompactionSanitizableEventType(eventType) {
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
			if cleaned, ok, err := sanitizeOpenAICompactionObjectItem(item); err == nil && ok {
				if start, end, spanOK := resolveGJSONRawSpan(out, 0, item); spanOK {
					next := make([]byte, 0, len(out)-(end-start)+len(cleaned))
					next = append(next, out[:start]...)
					next = append(next, cleaned...)
					next = append(next, out[end:]...)
					out = next
					changed = true
				} else if next, setErr := sjson.SetRawBytes(out, "item", cleaned); setErr == nil {
					out = next
					changed = true
				}
			}
		}
	}
	if effectiveType == "" ||
		effectiveType == "response.completed" ||
		effectiveType == "response.done" ||
		effectiveType == "response.incomplete" ||
		effectiveType == "response.cancelled" ||
		effectiveType == "response.canceled" {
		if changed {
			root = gjson.Parse(jsonView(out))
		}
		if output := root.Get("response.output"); output.IsArray() {
			if next, ok, err := rewriteJSONArrayItemsSinglePass(out, output, sanitizeOpenAICompactionObjectItem); err == nil && ok {
				out = next
				changed = true
			}
		}
	}
	if !changed {
		return data, false
	}
	return out, true
}

// sanitizeOpenAICompactionResponseJSONForClient strips leaked internal metadata
// fields from compaction/compaction_summary items inside a unary Responses or
// /responses/compact JSON payload in a single linear pass.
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
		if next, ok, err := rewriteJSONArrayItemsSinglePass(out, output, sanitizeOpenAICompactionObjectItem); err == nil && ok {
			out = next
			changed = true
			root = gjson.Parse(jsonView(out))
		}
	}
	if output := root.Get("response.output"); output.IsArray() {
		if next, ok, err := rewriteJSONArrayItemsSinglePass(out, output, sanitizeOpenAICompactionObjectItem); err == nil && ok {
			out = next
			changed = true
		}
	}
	if !changed {
		return body, false
	}
	return out, true
}

// sanitizeOpenAICompactionSSEBodyForClient sanitizes compaction metadata across
// raw buffered SSE text when SSE-to-JSON falls back to returning SSE verbatim.
// Multi-line data: events are assembled at blank-line event boundaries before
// sanitization so split JSON objects are handled cleanly.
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
	rawLines := bytes.Split(body, []byte("\n"))
	outLines := make([][]byte, 0, len(rawLines))
	eventLines := make([][]byte, 0, 8)
	changed := false

	flushEvent := func() {
		if len(eventLines) == 0 {
			return
		}
		eventType := ""
		var dataParts []string
		firstDataIdx := -1
		dataLineHasCR := false
		for i, rawLine := range eventLines {
			lineNoCR := bytes.TrimRight(rawLine, "\r")
			if ev, ok := extractOpenAISSEEventLine(string(lineNoCR)); ok {
				eventType = ev
				continue
			}
			if dataStr, ok := extractOpenAISSEDataLine(string(lineNoCR)); ok {
				if firstDataIdx < 0 {
					firstDataIdx = i
					dataLineHasCR = len(lineNoCR) < len(rawLine)
				}
				dataParts = append(dataParts, dataStr)
			}
		}
		if len(dataParts) > 0 {
			joined := strings.TrimSpace(strings.Join(dataParts, "\n"))
			if joined != "" && joined != "[DONE]" {
				if sanitized, ok := sanitizeOpenAICompactionSSEDataForClient([]byte(joined), eventType); ok {
					changed = true
					rebuilt := make([]byte, 0, len("data: ")+len(sanitized)+1)
					rebuilt = append(rebuilt, "data: "...)
					rebuilt = append(rebuilt, sanitized...)
					if dataLineHasCR {
						rebuilt = append(rebuilt, '\r')
					}
					for i, rawLine := range eventLines {
						lineNoCR := bytes.TrimRight(rawLine, "\r")
						if _, isData := extractOpenAISSEDataLine(string(lineNoCR)); isData {
							if i == firstDataIdx {
								outLines = append(outLines, rebuilt)
							}
							continue
						}
						outLines = append(outLines, rawLine)
					}
					eventLines = eventLines[:0]
					return
				}
			}
		}
		outLines = append(outLines, eventLines...)
		eventLines = eventLines[:0]
	}

	for _, rawLine := range rawLines {
		lineNoCR := bytes.TrimRight(rawLine, "\r")
		if len(bytes.TrimSpace(lineNoCR)) == 0 {
			flushEvent()
			outLines = append(outLines, rawLine)
			continue
		}
		eventLines = append(eventLines, rawLine)
	}
	flushEvent()

	if !changed {
		return body, false
	}
	return bytes.Join(outLines, []byte("\n")), true
}

// sanitizeOpenAICompactionInputMetadataBodyCtx strips leaked internal metadata
// fields (internal_chat_message_metadata_passthrough, metadata) specifically
// from inbound compaction/compaction_summary items on OpenAI Responses bodies
// in a single linear pass. Non-compaction bodies return (body, false, nil) with
// zero allocations.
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
	return rewriteJSONArrayItemsSinglePass(body, input, sanitizeOpenAICompactionObjectItem)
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

func openAICompactProbeHasNativeEncryptedContent(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	itemHasNativeEncrypted := func(item gjson.Result) bool {
		if !item.IsObject() || !isResponsesCompactionItemType(item.Get("type").String()) {
			return false
		}
		enc := strings.TrimSpace(item.Get("encrypted_content").String())
		if enc == "" {
			return false
		}
		_, synthetic := detectOpenAISyntheticCompactionPrefix(enc)
		return !synthetic
	}
	jsonOutputHasNative := func(raw []byte) bool {
		if len(raw) == 0 || !gjson.ValidBytes(raw) {
			return false
		}
		root := gjson.Parse(jsonView(raw))
		if !root.IsObject() {
			return false
		}
		for _, path := range []string{"output", "response.output"} {
			found := false
			root.Get(path).ForEach(func(_, item gjson.Result) bool {
				if itemHasNativeEncrypted(item) {
					found = true
					return false
				}
				return true
			})
			if found {
				return true
			}
		}
		return false
	}
	if jsonOutputHasNative(body) {
		return true
	}
	bodyText := string(body)
	// Only accept completed output_item.done (never bare output_item.added
	// placeholders that omit encrypted_content) or terminal response.output.
	foundDone := false
	forEachOpenAISSEFrame(bodyText, func(eventType string, data []byte) {
		if foundDone || eventType != "response.output_item.done" {
			return
		}
		if itemHasNativeEncrypted(gjson.GetBytes(data, "item")) {
			foundDone = true
		}
	})
	if foundDone {
		return true
	}
	if finalResponse, ok := extractCodexFinalResponse(bodyText); ok {
		return jsonOutputHasNative(finalResponse)
	}
	return false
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
			toWrite := merged
			if remoteRaw, found, err := redisCache.GetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID); err == nil && found {
				remoteMask := OpenAISIWCCapabilityMask(remoteRaw)
				toWrite |= remoteMask
				if missingLocally := remoteMask &^ merged; missingLocally != 0 {
					cache.recordUnsupported(accountID, missingLocally, time.Now())
				}
			}
			return redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(toWrite), ttl)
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
	_, _ = cache.clearBits(accountID, OpenAISIWCCapabilityNativeCompaction, time.Now())
	if redisCache, ok := s.cache.(OpenAISIWCCapabilityRedisCache); ok && redisCache != nil {
		ttl := cache.ttl
		writeFn := func(opCtx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(opCtx), openAISIWCCapabilityRedisOpTimeout)
			defer cancel()
			rawMask, found, err := redisCache.GetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
			if err != nil {
				// Never blind-delete on transient Redis read failure: sibling
				// replicas may hold unrelated capability bits (e.g. AudioVideo).
				slog.Warn("openai_compaction_synthetic_clear_redis_failed",
					"account_id", accountID,
					"stage", "get",
					"error", err,
				)
				return err
			}
			if !found {
				return nil
			}
			redisRemaining := OpenAISIWCCapabilityMask(rawMask) &^ OpenAISIWCCapabilityNativeCompaction
			var writeErr error
			if redisRemaining == 0 {
				writeErr = redisCache.DeleteOpenAISIWCUnsupportedCapabilities(writeCtx, accountID)
			} else {
				writeErr = redisCache.SetOpenAISIWCUnsupportedCapabilities(writeCtx, accountID, uint32(redisRemaining), ttl)
			}
			if writeErr != nil {
				slog.Warn("openai_compaction_synthetic_clear_redis_failed",
					"account_id", accountID,
					"stage", "write",
					"error", writeErr,
				)
			}
			return writeErr
		}
		if s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, "siwc_cap", "clear_synthetic_compaction_cap", writeFn) != nil {
			_ = writeFn(context.Background())
		}
	}
}

type syntheticCompactionRecoveryBudget struct {
	remainingAttempts int
	remainingBytes    int
}

func newSyntheticCompactionRecoveryBudget() *syntheticCompactionRecoveryBudget {
	return &syntheticCompactionRecoveryBudget{
		remainingAttempts: maxSyntheticCompactionRecoveryItemsReq,
		remainingBytes:    maxSyntheticCompactionRecoveryBytesReq,
	}
}

// decodeOpenAISyntheticCompactionSummary safely decodes known synthetic relay
// compaction payloads ("s2c2." gzipped JSON and "ocx1:" base64 markdown) under
// strict compressed/decompressed size bounds so reactive invalid_encrypted_content
// recovery can preserve conversation context instead of dropping history.
func decodeOpenAISyntheticCompactionSummary(encrypted string) (string, bool) {
	return decodeOpenAISyntheticCompactionSummaryWithBudget(encrypted, nil)
}

func decodeOpenAISyntheticCompactionSummaryWithBudget(encrypted string, budget *syntheticCompactionRecoveryBudget) (string, bool) {
	trimmed := strings.TrimSpace(encrypted)
	if len(trimmed) == 0 || len(trimmed) > maxSyntheticCompactionRawBytes {
		return "", false
	}
	prefix, ok := detectOpenAISyntheticCompactionPrefix(trimmed)
	if !ok {
		return "", false
	}
	itemDecodeCap := maxSyntheticCompactionDecodedBytes
	if budget != nil {
		if budget.remainingAttempts <= 0 || budget.remainingBytes <= 0 {
			return "", false
		}
		budget.remainingAttempts--
		if budget.remainingBytes < itemDecodeCap {
			itemDecodeCap = budget.remainingBytes
		}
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
		decompressed, exceeded, err := readBoundedBytes(gz, itemDecodeCap)
		if budget != nil {
			budget.remainingBytes = max(0, budget.remainingBytes-len(decompressed))
		}
		if err != nil || exceeded || len(decompressed) == 0 {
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
		decoded, ok := decodeBoundedBase64(payload, itemDecodeCap)
		if budget != nil {
			budget.remainingBytes = max(0, budget.remainingBytes-len(decoded))
		}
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

// readBoundedBytes reads at most maxBytes from r without unbounded io.ReadAll
// slice growth. If r yields more than maxBytes, it stops immediately and
// returns exceeded=true.
func readBoundedBytes(r io.Reader, maxBytes int) ([]byte, bool, error) {
	if maxBytes <= 0 {
		return nil, true, nil
	}
	initCap := min(maxBytes+1, syntheticCompactionInitialReadBufBytes)
	buf := make([]byte, 0, initCap)
	limit := maxBytes + 1
	var chunk [4096]byte
	for len(buf) < limit {
		toRead := min(len(chunk), limit-len(buf))
		n, err := r.Read(chunk[:toRead])
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			if len(buf) > maxBytes {
				return buf[:maxBytes], true, nil
			}
		}
		if err == io.EOF {
			return buf, false, nil
		}
		if err != nil {
			return buf, false, err
		}
	}
	return buf[:maxBytes], true, nil
}

func decodeBoundedBase64(raw string, maxDecodedBytes int) ([]byte, bool) {
	cleaned := strings.TrimSpace(raw)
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
		if cleaned == "" {
			return nil, false
		}
	}
	// Validate base64 padding strictly before decoding: reject interior '=',
	// >2 trailing '=', or padded payloads whose length is not a multiple of 4,
	// while still accepting both valid padded ("YQ==") and unpadded ("YQ") forms.
	padCount := 0
	for i := len(cleaned) - 1; i >= 0 && cleaned[i] == '='; i-- {
		padCount++
	}
	if padCount > 2 {
		return nil, false
	}
	if padCount > 0 {
		if len(cleaned)%4 != 0 {
			return nil, false
		}
		cleaned = cleaned[:len(cleaned)-padCount]
	}
	if cleaned == "" || strings.ContainsRune(cleaned, '=') || len(cleaned)%4 == 1 {
		return nil, false
	}
	enc := base64.RawStdEncoding
	if strings.ContainsAny(cleaned, "-_") {
		enc = base64.RawURLEncoding
	}
	if enc.DecodedLen(len(cleaned)) > maxDecodedBytes {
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
