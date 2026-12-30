package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (s *OpenAIGatewayService) validateUpstreamBaseURL(raw string) (string, error) {
	normalized, err := s.validateOutboundURL(raw)
	if err != nil {
		return "", fmt.Errorf("invalid base_url: %w", err)
	}
	return normalized, nil
}

// validateOutboundURL 按 security.url_allowlist 策略校验网关主动连接的出站 URL。
func (s *OpenAIGatewayService) validateOutboundURL(raw string) (string, error) {
	if s.cfg == nil {
		return urlvalidator.ValidateURLFormat(raw, false)
	}
	if !s.cfg.Security.URLAllowlist.Enabled {
		return urlvalidator.ValidateURLFormat(raw, s.cfg.Security.URLAllowlist.AllowInsecureHTTP)
	}
	return urlvalidator.ValidateHTTPSURL(raw, urlvalidator.ValidationOptions{
		AllowedHosts:     s.cfg.Security.URLAllowlist.UpstreamHosts,
		RequireAllowlist: true,
		AllowPrivate:     s.cfg.Security.URLAllowlist.AllowPrivateHosts,
	})
}

// buildOpenAIResponsesURL 组装 OpenAI Responses 端点。
// - base 以 /v1 结尾：追加 /responses
// - base 以其他版本段结尾（如 /v4）：追加 /responses
// - base 已是 /v1/responses：原样返回
// - base 已是无版本 /responses：改写为 /v1/responses
// - 其他情况：追加 /v1/responses
func buildOpenAIResponsesURL(base string) string {
	return buildOpenAIEndpointURL(base, "/v1/responses")
}

// buildOpenAIResponsesURLForPlatform 组装 Responses 端点（平台感知）。
// DeepSeek 官方 Responses 端点为 /responses（无 /v1 前缀，适配 Codex）；
// 其余平台维持 /v1/responses。
func buildOpenAIResponsesURLForPlatform(platform string, base string) string {
	if platform == PlatformDeepseek {
		return buildOpenAIEndpointURL(base, "/responses")
	}
	return buildOpenAIResponsesURL(base)
}

func isOpenAIResponsesReasoningModelPreservingNone(model string) bool {
	raw := strings.ToLower(strings.TrimSpace(codexProviderQualifiedModelID(model)))
	if raw == "" || strings.HasPrefix(raw, "gpt-image") || strings.Contains(raw, "-chat") {
		return false
	}
	if strings.HasPrefix(raw, "codex-") {
		return true
	}
	for _, prefix := range []string{"o1", "o3", "o4"} {
		if raw == prefix || strings.HasPrefix(raw, prefix+"-") {
			return true
		}
	}
	normalized := canonicalizeOpenAIModelAliasSpelling(raw)
	if normalized == "" || strings.HasPrefix(normalized, "gpt-image") || strings.Contains(normalized, "-chat") {
		return false
	}
	if isOpenAICodexReasoningGPTModel(normalized) {
		return true
	}
	return normalized == "gpt-6" || strings.HasPrefix(normalized, "gpt-6.") || strings.HasPrefix(normalized, "gpt-6-")
}

func shouldPreserveOpenAIResponsesNoneReasoningEffort(account *Account, requestedModel string) bool {
	if account == nil {
		return false
	}
	// DeepSeek native Responses accepts none as an explicit thinking switch.
	// Omitting it enables thinking and can make a forced function call invalid.
	if account.Platform == PlatformDeepseek {
		return true
	}
	if account.IsOpenAIPassthroughEnabled() {
		return true
	}
	if account.IsOpenAIOAuthLike() {
		return true
	}
	if !account.IsOpenAIApiKey() {
		return false
	}
	baseURL := strings.TrimSpace(account.GetCredential("base_url"))
	if baseURL == "" || isOfficialOpenAIModelsBaseURL(baseURL) {
		return true
	}
	// Third-party OpenAI-compatible relays serving OpenAI reasoning models
	// (gpt-5*, gpt-6*, o1/o3/o4, codex-*) follow OpenAI reasoning semantics:
	// stripping "none" turns it into omission, which can silently escalate
	// reasoning to a heavy upstream default (e.g. gpt-6.2-sol defaults omitted
	// reasoning to "max" instead of returning 400 or disabling reasoning).
	// Keep stripping Codex's catalog-only "none" placeholder only for
	// non-reasoning and non-OpenAI compatible models (e.g. gpt-4o, k3.1-pro).
	if account.Platform == PlatformOpenAI {
		if reqModel := strings.TrimSpace(requestedModel); reqModel != "" {
			effectiveModel := strings.TrimSpace(account.mappedModelForRequest(reqModel))
			if effectiveModel == "" {
				effectiveModel = reqModel
			}
			return isOpenAIResponsesReasoningModelPreservingNone(effectiveModel)
		}
	}
	return false
}

// Codex 0.149.0 needs a single advertised effort to directly select a visible
// non-reasoning model. Treat that catalog-only "none" value as omission for
// compatible upstreams on non-reasoning models, while preserving official
// OpenAI reasoning semantics (including OpenAI reasoning models via relays).
func filterOpenAIResponsesNoneReasoningEffortForAccount(c *gin.Context, account *Account, body []byte) ([]byte, error) {
	if len(body) == 0 {
		return body, nil
	}
	model := RequestBodyTop(c, body).Get("model").String()
	if shouldPreserveOpenAIResponsesNoneReasoningEffort(account, model) {
		return body, nil
	}

	// RequestBodyTop is asked again after each delete: the rewritten body is a new
	// slice and gets its own index, so a lookup never sees the pre-delete bytes.
	out := body
	for _, path := range []string{"reasoning.effort", "reasoning_effort"} {
		effort := RequestBodyTop(c, out).Get(path)
		if effort.Type != gjson.String || !strings.EqualFold(strings.TrimSpace(effort.String()), "none") {
			continue
		}
		next, err := sjson.DeleteBytes(out, path)
		if err != nil {
			return body, fmt.Errorf("strip %s none placeholder: %w", path, err)
		}
		out = next
	}
	if reasoning := RequestBodyTop(c, out).Get("reasoning"); reasoning.IsObject() && len(reasoning.Map()) == 0 {
		next, err := sjson.DeleteBytes(out, "reasoning")
		if err != nil {
			return body, fmt.Errorf("strip empty reasoning object: %w", err)
		}
		out = next
	}
	return out, nil
}

func deleteOpenAIResponsesNoneReasoningEffortFromObject(account *Account, body map[string]any) {
	if body == nil {
		return
	}
	model, _ := body["model"].(string)
	if shouldPreserveOpenAIResponsesNoneReasoningEffort(account, model) {
		return
	}
	if effort, ok := body["reasoning_effort"].(string); ok && strings.EqualFold(strings.TrimSpace(effort), "none") {
		delete(body, "reasoning_effort")
	}
	reasoning, ok := body["reasoning"].(map[string]any)
	if !ok {
		return
	}
	if effort, ok := reasoning["effort"].(string); ok && strings.EqualFold(strings.TrimSpace(effort), "none") {
		delete(reasoning, "effort")
	}
	if len(reasoning) == 0 {
		delete(body, "reasoning")
	}
}

// normalizeDeepSeekResponsesRequestBody 适配无状态 CN Responses 端点：
// 强制 store=false 并清除 previous_response_id（DeepSeek / Kimi 官方
// Responses 均不支持服务端状态存储，携带这些字段会被拒绝）。
// 非原生 Responses 协议账号原样返回。
// stripUnsupportedDeepSeekResponseFormat removes a response_format DeepSeek
// refuses outright. Upstream answers json_schema with
// "This response_format type is unavailable now"; sending it costs the user a
// retry for a feature the model simply does not have.
func stripUnsupportedDeepSeekResponseFormat(body []byte) []byte {
	if gjson.GetBytes(body, "response_format.type").String() != "json_schema" {
		return body
	}
	if stripped, err := sjson.DeleteBytes(body, "response_format"); err == nil {
		return stripped
	}
	return body
}

// responsesCallPairsIntact reports whether every tool call still has its output.
// DeepSeek rejects the whole turn with "No tool output found for tool call X"
// when a rewrite drops one, so a rewrite that breaks the pairing is not applied.
func responsesCallPairsIntact(input any) bool {
	items, ok := input.([]any)
	if !ok {
		return true
	}
	calls := make(map[string]struct{})
	outputs := make(map[string]struct{})
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := item["type"].(string)
		callID, _ := item["call_id"].(string)
		switch typ {
		case "function_call", "custom_tool_call", "local_shell_call":
			if callID != "" {
				calls[callID] = struct{}{}
			}
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
			if callID != "" {
				outputs[callID] = struct{}{}
			}
		}
	}
	for id := range calls {
		if _, ok := outputs[id]; !ok {
			return false
		}
	}
	return true
}

// stripDeepSeekReasoningSummarySwitches drops reasoning.summary and
// reasoning.generate_summary, then a reasoning object left empty, with the result
// of three sjson deletes but far less copying: a delete whose nested key is
// missing still copies everything in front of the reasoning key (usually the
// whole input) before sjson finds out, and every delete that does apply copies
// the whole body again. Here the two keys come out of the small reasoning object
// and the body is rebuilt once, around it.
func stripDeepSeekReasoningSummarySwitches(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	s := jsonView(body)
	objStart := jsonSkipSpace(s, 0)
	if objStart >= len(s) || s[objStart] != '{' {
		return body
	}
	i := objStart + 1
	prevValEnd := 0
	for {
		i = jsonSkipSpace(s, i)
		if i >= len(s) {
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		if s[i] == '}' {
			return body
		}
		if s[i] == ',' {
			i++
			continue
		}
		if s[i] != '"' {
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		kEnd, kEsc, kOK := jsonSkipString(s, i)
		if !kOK || kEsc {
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		kStart := i
		key := s[kStart+1 : kEnd-1]
		i = jsonSkipSpace(s, kEnd)
		if i >= len(s) || s[i] != ':' {
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		vStart := jsonSkipSpace(s, i+1)
		if vStart >= len(s) {
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		switch s[vStart] {
		case '"', '{', '[', 't', 'f', 'n', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		default:
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		vEnd, vOK := jsonSkipValue(s, vStart)
		if !vOK {
			return legacyStripDeepSeekReasoningSummarySwitches(body)
		}
		if key != "reasoning" {
			prevValEnd = vEnd
			i = vEnd
			continue
		}

		// Found first top-level "reasoning" member.
		if s[vStart] != '{' {
			return body
		}
		var rMembersBuf [8]jsonObjMember
		rMembers := rMembersBuf[:0]
		var dropBuf [2]int
		drops := dropBuf[:0]
		summaryCount := 0
		genSummaryCount := 0
		ri := vStart + 1
		for {
			ri = jsonSkipSpace(s, ri)
			if ri >= vEnd {
				return legacyStripDeepSeekReasoningSummarySwitches(body)
			}
			if s[ri] == '}' {
				break
			}
			if s[ri] == ',' {
				ri++
				continue
			}
			if s[ri] != '"' {
				return legacyStripDeepSeekReasoningSummarySwitches(body)
			}
			rkEnd, rkEsc, rkOK := jsonSkipString(s, ri)
			if !rkOK || rkEsc {
				return legacyStripDeepSeekReasoningSummarySwitches(body)
			}
			rk := s[ri+1 : rkEnd-1]
			col := jsonSkipSpace(s, rkEnd)
			if col >= vEnd || s[col] != ':' {
				return legacyStripDeepSeekReasoningSummarySwitches(body)
			}
			rvStart := jsonSkipSpace(s, col+1)
			rvEnd, rvOK := jsonSkipValue(s, rvStart)
			if !rvOK || rvEnd > vEnd {
				return legacyStripDeepSeekReasoningSummarySwitches(body)
			}
			idx := len(rMembers)
			rMembers = append(rMembers, jsonObjMember{start: ri, end: rvEnd})
			switch rk {
			case "summary":
				summaryCount++
				if summaryCount > 1 {
					return legacyStripDeepSeekReasoningSummarySwitches(body)
				}
				drops = append(drops, idx)
			case "generate_summary":
				genSummaryCount++
				if genSummaryCount > 1 {
					return legacyStripDeepSeekReasoningSummarySwitches(body)
				}
				drops = append(drops, idx)
			}
			ri = rvEnd
		}

		if len(rMembers) > 0 && len(drops) == 0 {
			return body
		}
		if len(drops) == len(rMembers) {
			next := jsonSkipSpace(s, vEnd)
			tightBefore := (prevValEnd == 0 && kStart == objStart+1) || (prevValEnd > 0 && body[kStart-1] == ',')
			if tightBefore && next < len(s) && s[next] == ',' && next == vEnd && next+1 < len(s) && jsonSkipSpace(s, next+1) == next+1 {
				out, err := applyJSONEdits(body, []jsonEdit{{start: kStart, end: next + 1}})
				if err == nil {
					return out
				}
			} else if next < len(s) && s[next] == '}' && next == vEnd {
				if prevValEnd > 0 && body[prevValEnd] == ',' && kStart == prevValEnd+1 {
					out, err := applyJSONEdits(body, []jsonEdit{{start: prevValEnd, end: vEnd}})
					if err == nil {
						return out
					}
				} else if prevValEnd == 0 && kStart == objStart+1 {
					out, err := applyJSONEdits(body, []jsonEdit{{start: kStart, end: vEnd}})
					if err == nil {
						return out
					}
				}
			}
			if nextOut, err := sjson.DeleteBytes(body, "reasoning"); err == nil {
				return nextOut
			}
			return body
		}

		if jsonObjMembersTight(body, vStart, rMembers) {
			var editBuf [2]jsonEdit
			edits := appendJSONMemberDrops(editBuf[:0], rMembers, drops...)
			if out, err := applyJSONEdits(body, edits); err == nil {
				return out
			}
		}
		return legacyStripDeepSeekReasoningSummarySwitches(body)
	}
}

func legacyStripDeepSeekReasoningSummarySwitches(body []byte) []byte {
	reasoning := gjson.GetBytes(body, "reasoning")
	if reasoning.IsObject() {
		nested := []byte(reasoning.Raw)
		stripped := false
		for _, key := range []string{"summary", "generate_summary"} {
			if !gjson.GetBytes(nested, key).Exists() {
				continue
			}
			if next, err := sjson.DeleteBytes(nested, key); err == nil {
				nested, stripped = next, true
			}
		}
		if stripped {
			// The splice sjson performs for a nested path.
			out := make([]byte, 0, len(body)-len(reasoning.Raw)+len(nested))
			out = append(out, body[:reasoning.Index]...)
			out = append(out, nested...)
			out = append(out, body[reasoning.Index+len(reasoning.Raw):]...)
			body = out
			reasoning = gjson.ParseBytes(nested)
		}
	}
	if reasoning.IsObject() && len(reasoning.Map()) == 0 {
		if next, err := sjson.DeleteBytes(body, "reasoning"); err == nil {
			body = next
		}
	}
	return body
}

type responsesInputSpanKind uint8

const (
	responsesInputSpanOther responsesInputSpanKind = iota
	responsesInputSpanToolOutput
	responsesInputSpanBatchInstruction
)

func classifyResponsesInputItemSpan(body []byte, objStart, objEnd int) (responsesInputSpanKind, bool) {
	if objStart < 0 || objEnd > len(body) || objStart >= objEnd || body[objStart] != '{' {
		return responsesInputSpanOther, true
	}
	var tStart, tEnd, rStart, rEnd int
	var hasType, hasRole, dup bool
	walkOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		switch key {
		case "type":
			if hasType {
				dup = true
				return false
			}
			hasType = true
			tStart, tEnd = valStart, valEnd
		case "role":
			if hasRole {
				dup = true
				return false
			}
			hasRole = true
			rStart, rEnd = valStart, valEnd
		}
		return true
	})
	if !walkOK || dup {
		return responsesInputSpanOther, false
	}
	itemType := ""
	if hasType && body[tStart] == '"' {
		decoded, ok := decodeJSONStringSpan(body, tStart, tEnd)
		if !ok {
			return responsesInputSpanOther, false
		}
		itemType = strings.TrimSpace(decoded)
	}
	if isResponsesToolOutputType(itemType) {
		return responsesInputSpanToolOutput, true
	}
	if itemType == "" || itemType == "message" {
		if hasRole && body[rStart] == '"' {
			role, ok := decodeJSONStringSpan(body, rStart, rEnd)
			if !ok {
				return responsesInputSpanOther, false
			}
			role = strings.TrimSpace(role)
			if role == "developer" || role == "system" {
				return responsesInputSpanBatchInstruction, true
			}
		}
	}
	return responsesInputSpanOther, true
}

// spliceTopLevelJSONInputMessages replaces only the top-level "input" and/or
// "messages" value spans in body when root is a valid JSON object without
// escaped or duplicate target keys, preserving all sibling root fields (such as
// `tools` and `instructions`) and top-level key ordering byte-for-byte.
func spliceTopLevelJSONInputMessages(body, inputRaw, messagesRaw []byte) ([]byte, bool) {
	if len(inputRaw) == 0 && len(messagesRaw) == 0 {
		return body, true
	}
	if !validJSON(body) || !utf8.Valid(body) {
		return nil, false
	}
	objStart := skipJSONWhitespace(body, 0)
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objStart >= objEnd || body[objStart] != '{' || body[objEnd-1] != '}' {
		return nil, false
	}
	var inStart, inEnd, msgStart, msgEnd int
	var hasIn, hasMsg, dup bool
	rootOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		switch key {
		case "input":
			if len(inputRaw) > 0 {
				if hasIn {
					dup = true
					return false
				}
				hasIn = true
				inStart, inEnd = valStart, valEnd
			}
		case "messages":
			if len(messagesRaw) > 0 {
				if hasMsg {
					dup = true
					return false
				}
				hasMsg = true
				msgStart, msgEnd = valStart, valEnd
			}
		}
		return true
	})
	if !rootOK || dup {
		return nil, false
	}
	var edits [2]jsonEdit
	nEdits := 0
	if len(inputRaw) > 0 {
		if !hasIn {
			return nil, false
		}
		edits[nEdits] = jsonEdit{start: inStart, end: inEnd, replacement: string(inputRaw)}
		nEdits++
	}
	if len(messagesRaw) > 0 {
		if !hasMsg {
			return nil, false
		}
		edits[nEdits] = jsonEdit{start: msgStart, end: msgEnd, replacement: string(messagesRaw)}
		nEdits++
	}
	if nEdits == 2 && edits[1].start < edits[0].start {
		edits[0], edits[1] = edits[1], edits[0]
	}
	out, err := applyJSONEdits(body, edits[:nEdits])
	if err != nil {
		return nil, false
	}
	return out, true
}

// liftResponsesInputToolOutputMediaPreservingUntouched lifts media out of
// tool-output batches inside body[arrStart:arrEnd] while keeping every
// untouched input element (including all earlier conversation turns)
// byte-for-byte identical.
func liftResponsesInputToolOutputMediaPreservingUntouched(body []byte, arrStart, arrEnd int) ([]byte, bool, bool) {
	type elemEntry struct {
		start int
		end   int
		kind  responsesInputSpanKind
	}
	var elems []elemEntry
	failed := false
	walkOK := jsonForEachElementSpan(body, arrStart, arrEnd, func(eStart, eEnd int) bool {
		kind, ok := classifyResponsesInputItemSpan(body, eStart, eEnd)
		if !ok {
			failed = true
			return false
		}
		elems = append(elems, elemEntry{start: eStart, end: eEnd, kind: kind})
		return true
	})
	if !walkOK || failed {
		return nil, false, false
	}
	if len(elems) == 0 {
		return nil, false, true
	}

	bodyStr := jsonView(body)
	var out bytes.Buffer
	changed := false
	needComma := false
	appendRawElem := func(raw []byte) {
		if needComma {
			_ = out.WriteByte(',')
		}
		_, _ = out.Write(raw)
		needComma = true
	}

	// Copy the exact original prefix bytes (including any pretty-printed
	// whitespace/indentation and the separator before elems[copyUpTo]) so
	// every byte before the first rewritten item stays identical.
	ensureOutStarted := func(copyUpTo int) {
		if changed {
			return
		}
		changed = true
		out.Grow((arrEnd - arrStart) + 256)
		_, _ = out.Write(body[arrStart:elems[copyUpTo].start])
		needComma = false
	}

	for i := 0; i < len(elems); {
		if elems[i].kind != responsesInputSpanToolOutput {
			if changed {
				appendRawElem(body[elems[i].start:elems[i].end])
			}
			i++
			continue
		}

		batchStart := i
		batchMayHaveMedia := false
		for i < len(elems) && (elems[i].kind == responsesInputSpanToolOutput || elems[i].kind == responsesInputSpanBatchInstruction) {
			if elems[i].kind == responsesInputSpanToolOutput && !batchMayHaveMedia {
				if responsesItemMayHaveToolOutputMedia(bodyStr[elems[i].start:elems[i].end]) {
					batchMayHaveMedia = true
				}
			}
			i++
		}

		if !batchMayHaveMedia {
			if changed {
				for k := batchStart; k < i; k++ {
					appendRawElem(body[elems[k].start:elems[k].end])
				}
			}
			continue
		}

		// Preserve unchanged tool outputs and trailing developer/system
		// notices inside the lifted batch as exact raw spans; decode only
		// candidate media-bearing tool outputs.
		outputsRaw := make([][]byte, 0, i-batchStart)
		trailingRaw := make([][]byte, 0)
		var changedOrigSpans []int
		var singleMediaMsg any
		batchChanged := false
		for k := batchStart; k < i; k++ {
			rawSpan := body[elems[k].start:elems[k].end]
			if elems[k].kind == responsesInputSpanBatchInstruction {
				trailingRaw = append(trailingRaw, rawSpan)
				continue
			}
			if !responsesItemMayHaveToolOutputMedia(bodyStr[elems[k].start:elems[k].end]) {
				outputsRaw = append(outputsRaw, rawSpan)
				continue
			}
			var decodedItem any
			if err := decodeOpenAIJSONUseNumber(rawSpan, &decodedItem); err != nil {
				return nil, false, false
			}
			liftedSingle, did := apicompat.LiftResponsesToolOutputMedia([]any{decodedItem})
			if !did {
				outputsRaw = append(outputsRaw, rawSpan)
				continue
			}
			liftedSlice, ok := liftedSingle.([]any)
			if !ok || len(liftedSlice) == 0 {
				return nil, false, false
			}
			rewrittenOutput, err := marshalOpenAIUpstreamJSON(liftedSlice[0])
			if err != nil {
				return nil, false, false
			}
			outputsRaw = append(outputsRaw, rewrittenOutput)
			changedOrigSpans = append(changedOrigSpans, k)
			if len(liftedSlice) > 1 {
				singleMediaMsg = liftedSlice[1]
			}
			batchChanged = true
		}

		if !batchChanged {
			if changed {
				for k := batchStart; k < i; k++ {
					appendRawElem(body[elems[k].start:elems[k].end])
				}
			}
			continue
		}

		var mediaMsgRaw []byte
		if len(changedOrigSpans) == 1 {
			if singleMediaMsg != nil {
				encoded, err := marshalOpenAIUpstreamJSON(singleMediaMsg)
				if err != nil {
					return nil, false, false
				}
				mediaMsgRaw = encoded
			}
		} else {
			// Multiple media-bearing tool outputs in one parallel batch share a
			// single combined user media message with deduplicated call_id headers.
			combinedItems := make([]any, 0, len(changedOrigSpans))
			for _, idx := range changedOrigSpans {
				var item any
				if err := decodeOpenAIJSONUseNumber(body[elems[idx].start:elems[idx].end], &item); err != nil {
					return nil, false, false
				}
				combinedItems = append(combinedItems, item)
			}
			liftedCombined, did := apicompat.LiftResponsesToolOutputMedia(combinedItems)
			if !did {
				return nil, false, false
			}
			liftedSlice, ok := liftedCombined.([]any)
			if !ok || len(liftedSlice) < len(changedOrigSpans) {
				return nil, false, false
			}
			if len(liftedSlice) > len(changedOrigSpans) {
				encoded, err := marshalOpenAIUpstreamJSON(liftedSlice[len(changedOrigSpans)])
				if err != nil {
					return nil, false, false
				}
				mediaMsgRaw = encoded
			}
		}

		ensureOutStarted(batchStart)
		for _, raw := range outputsRaw {
			appendRawElem(raw)
		}
		if len(mediaMsgRaw) > 0 {
			appendRawElem(mediaMsgRaw)
		}
		for _, raw := range trailingRaw {
			appendRawElem(raw)
		}
	}

	if !changed {
		return nil, false, true
	}
	_, _ = out.Write(body[elems[len(elems)-1].end:arrEnd])
	return out.Bytes(), true, true
}

func tryLiftDeepSeekResponsesToolOutputMediaSpan(body []byte) ([]byte, bool) {
	if !validJSON(body) || !utf8.Valid(body) {
		return nil, false
	}
	objStart := skipJSONWhitespace(body, 0)
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objStart >= objEnd || body[objStart] != '{' || body[objEnd-1] != '}' {
		return nil, false
	}
	var inStart, inEnd int
	var hasIn, dupIn bool
	rootOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		if key == "input" {
			if hasIn {
				dupIn = true
				return false
			}
			hasIn = true
			inStart, inEnd = valStart, valEnd
		}
		return true
	})
	if !rootOK || dupIn {
		return nil, false
	}
	if !hasIn || body[inStart] != '[' {
		return body, true
	}

	rebuiltInput, changed, handled := liftResponsesInputToolOutputMediaPreservingUntouched(body, inStart, inEnd)
	if !handled {
		// An element inside input had escaped/duplicate type or role keys:
		// decode only the input array and splice it back into body so tools,
		// instructions, and all sibling root keys still stay byte-identical.
		var input any
		if err := decodeOpenAIJSONUseNumber(body[inStart:inEnd], &input); err != nil {
			return nil, false
		}
		lifted, did := apicompat.LiftResponsesToolOutputMedia(input)
		if !did {
			return body, true
		}
		encoded, err := marshalOpenAIUpstreamJSON(lifted)
		if err != nil {
			return nil, false
		}
		rebuiltInput = encoded
		changed = true
	}
	if !changed {
		return body, true
	}
	out, err := applyJSONEdits(body, []jsonEdit{{start: inStart, end: inEnd, replacement: string(rebuiltInput)}})
	if err != nil {
		return nil, false
	}
	return out, true
}

func liftDeepSeekResponsesToolOutputMedia(body []byte) []byte {
	if len(body) == 0 || !responsesBodyMayHaveToolOutputMedia(body) {
		return body
	}
	if out, handled := tryLiftDeepSeekResponsesToolOutputMediaSpan(body); handled {
		return out
	}
	var requestBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &requestBody); err != nil {
		return body
	}
	input, exists := requestBody["input"]
	if !exists {
		return body
	}
	lifted, changed := apicompat.LiftResponsesToolOutputMedia(input)
	if !changed {
		return body
	}
	requestBody["input"] = lifted
	rebuilt, err := marshalOpenAIUpstreamJSON(requestBody)
	if err != nil {
		return body
	}
	return rebuilt
}

func jsonArrayMayContainTrackedCall(raw []byte, depth int) bool {
	if depth > jsonProbeMaxDepth || len(raw) == 0 || raw[0] != '[' {
		return true
	}
	mayHave := false
	ok := jsonForEachElement(jsonView(raw), func(elem string) bool {
		if elem[0] == '[' {
			if jsonArrayMayContainTrackedCall([]byte(elem), depth+1) {
				mayHave = true
				return false
			}
			return true
		}
		if elem[0] != '{' {
			return true
		}
		var typ, callID, id, content string
		var seenType, seenCall, seenID, seenContent, bad bool
		objOK := jsonForEachMember(elem, func(key, val string) bool {
			var plain bool
			switch key {
			case "type":
				bad = bad || seenType
				seenType = true
				typ, plain = jsonPlainString(val)
				bad = bad || !plain
			case "call_id":
				bad = bad || seenCall
				seenCall = true
				callID, plain = jsonPlainString(val)
				bad = bad || !plain
			case "id":
				bad = bad || seenID
				seenID = true
				id, plain = jsonPlainString(val)
				bad = bad || !plain
			case "content":
				bad = bad || seenContent
				seenContent = true
				content = val
			}
			return !bad
		})
		if !objOK || bad {
			mayHave = true
			return false
		}
		kind := strings.TrimSpace(typ)
		if kind != "" && kind != "message" && kind != "reasoning" {
			if strings.TrimSpace(callID) != "" || strings.HasPrefix(strings.TrimSpace(id), "call_") {
				mayHave = true
				return false
			}
		}
		if seenContent && content[0] == '[' {
			if jsonArrayMayContainTrackedCall([]byte(content), depth+1) {
				mayHave = true
				return false
			}
		}
		return true
	})
	return mayHave || !ok
}

func tryRenameDeepSeekNativeDuplicateCallIDsSpan(body []byte) ([]byte, bool) {
	if !validJSON(body) || !utf8.Valid(body) {
		return nil, false
	}
	objStart := skipJSONWhitespace(body, 0)
	objEnd := len(body)
	for objEnd > objStart && isJSONSpace(body[objEnd-1]) {
		objEnd--
	}
	if objStart >= objEnd || body[objStart] != '{' || body[objEnd-1] != '}' {
		return nil, false
	}
	var inStart, inEnd int
	var hasIn, dupIn bool
	rootOK := jsonForEachMemberSpan(body, objStart, objEnd, func(key string, valStart, valEnd, _, _ int) bool {
		if key == "input" {
			if hasIn {
				dupIn = true
				return false
			}
			hasIn = true
			inStart, inEnd = valStart, valEnd
		}
		return true
	})
	if !rootOK || dupIn {
		return nil, false
	}
	if !hasIn || body[inStart] != '[' {
		return body, true
	}

	type trackedSpanItem struct {
		callID      string
		slot        string
		itemID      string
		hasCallSpan bool
		callStart   int
		callEnd     int
		hasIDSpan   bool
		idStart     int
		idEnd       int
	}
	var hits []trackedSpanItem
	failed := false
	walkOK := jsonForEachElementSpan(body, inStart, inEnd, func(eStart, eEnd int) bool {
		if body[eStart] == '[' {
			failed = true
			return false
		}
		if body[eStart] != '{' {
			return true
		}
		var tStart, tEnd, cStart, cEnd, iStart, iEnd int
		var hasType, hasCall, hasID, hasContent, dup bool
		itemOK := jsonForEachMemberSpan(body, eStart, eEnd, func(key string, valStart, valEnd, _, _ int) bool {
			switch key {
			case "type":
				if hasType {
					dup = true
					return false
				}
				hasType = true
				tStart, tEnd = valStart, valEnd
			case "call_id":
				if hasCall {
					dup = true
					return false
				}
				hasCall = true
				cStart, cEnd = valStart, valEnd
			case "id":
				if hasID {
					dup = true
					return false
				}
				hasID = true
				iStart, iEnd = valStart, valEnd
			case "content":
				if hasContent {
					dup = true
					return false
				}
				hasContent = true
				if valStart < valEnd && body[valStart] == '[' && jsonArrayMayContainTrackedCall(body[valStart:valEnd], 0) {
					// Nested content array may contain tracked calls; fall back to full decoder.
					dup = true
					return false
				}
			}
			return true
		})
		if !itemOK || dup {
			failed = true
			return false
		}
		itemType := ""
		if hasType && body[tStart] == '"' {
			decoded, ok := decodeJSONStringSpan(body, tStart, tEnd)
			if !ok {
				failed = true
				return false
			}
			itemType = strings.TrimSpace(decoded)
		}
		if itemType == "" || itemType == "message" || itemType == "reasoning" {
			return true
		}
		callID := ""
		hasCallSpan := false
		if hasCall && body[cStart] == '"' {
			decoded, ok := decodeJSONStringSpan(body, cStart, cEnd)
			if !ok {
				failed = true
				return false
			}
			if trimmed := strings.TrimSpace(decoded); trimmed != "" {
				callID = trimmed
				hasCallSpan = true
			}
		}
		itemID := ""
		hasIDSpan := false
		if hasID && body[iStart] == '"' {
			decoded, ok := decodeJSONStringSpan(body, iStart, iEnd)
			if !ok {
				failed = true
				return false
			}
			if trimmed := strings.TrimSpace(decoded); trimmed != "" {
				itemID = trimmed
				hasIDSpan = true
			}
		}
		if callID == "" && strings.HasPrefix(itemID, "call_") {
			callID = itemID
		}
		if callID == "" {
			return true
		}
		slot := "call"
		if strings.Contains(itemType, "output") {
			slot = "output"
		}
		hits = append(hits, trackedSpanItem{
			callID:      callID,
			slot:        slot,
			itemID:      itemID,
			hasCallSpan: hasCallSpan,
			callStart:   cStart,
			callEnd:     cEnd,
			hasIDSpan:   hasIDSpan,
			idStart:     iStart,
			idEnd:       iEnd,
		})
		return true
	})
	if !walkOK || failed {
		return nil, false
	}
	if len(hits) <= 1 {
		return body, true
	}

	type spanGroup struct {
		items     []int
		callCount int
		outCount  int
	}
	groups := make(map[string]*spanGroup, len(hits))
	order := make([]string, 0, len(hits))
	hasDup := false
	for idx, hit := range hits {
		g := groups[hit.callID]
		if g == nil {
			g = &spanGroup{}
			groups[hit.callID] = g
			order = append(order, hit.callID)
		}
		g.items = append(g.items, idx)
		if hit.slot == "output" {
			g.outCount++
			if g.outCount > 1 {
				hasDup = true
			}
		} else {
			g.callCount++
			if g.callCount > 1 {
				hasDup = true
			}
		}
	}
	if !hasDup {
		return body, true
	}

	usedIDs := make(map[string]struct{}, len(hits)*2)
	for _, hit := range hits {
		usedIDs[hit.callID] = struct{}{}
		if hit.itemID != "" {
			usedIDs[hit.itemID] = struct{}{}
		}
	}

	edits := make([]jsonEdit, 0, 8)
	appendRenameEdits := func(hitIdx int, origID, newID string) bool {
		encoded, err := marshalOpenAIUpstreamJSON(newID)
		if err != nil {
			return false
		}
		rep := string(encoded)
		hit := hits[hitIdx]
		if hit.hasCallSpan {
			edits = append(edits, jsonEdit{start: hit.callStart, end: hit.callEnd, replacement: rep})
		}
		if hit.hasIDSpan && hit.itemID == origID {
			edits = append(edits, jsonEdit{start: hit.idStart, end: hit.idEnd, replacement: rep})
		}
		return true
	}

	for _, origID := range order {
		g := groups[origID]
		if g.callCount <= 1 && g.outCount <= 1 {
			continue
		}
		firstUsed := false
		suffix := 2
		allocID := func() string {
			if !firstUsed {
				firstUsed = true
				return origID
			}
			for {
				candidate := origID + "_dup" + strconv.Itoa(suffix)
				suffix++
				if _, exists := usedIDs[candidate]; !exists {
					usedIDs[candidate] = struct{}{}
					return candidate
				}
			}
		}
		pendingCalls := make([]string, 0, g.callCount)
		for _, hitIdx := range g.items {
			var assigned string
			if hits[hitIdx].slot == "output" {
				if len(pendingCalls) > 0 {
					assigned = pendingCalls[0]
					pendingCalls = pendingCalls[1:]
				} else {
					assigned = allocID()
				}
			} else {
				assigned = allocID()
				pendingCalls = append(pendingCalls, assigned)
			}
			if assigned != origID && !appendRenameEdits(hitIdx, origID, assigned) {
				return nil, false
			}
		}
	}
	if len(edits) == 0 {
		return body, true
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	out, err := applyJSONEdits(body, edits)
	if err != nil {
		return nil, false
	}
	return out, true
}

// renameDeepSeekNativeDuplicateCallIDs deterministically renames 2nd+ repeated
// call_ids (and their paired outputs) on the native DeepSeek /v1/responses path
// while keeping bodies without duplicates 100% byte-identical (zero allocations)
// and preserving all prefix bytes before the first duplicate item intact.
func renameDeepSeekNativeDuplicateCallIDs(body []byte) []byte {
	if len(body) == 0 || !responsesBodyMayHaveDuplicateCallIDs(body) {
		return body
	}
	if out, handled := tryRenameDeepSeekNativeDuplicateCallIDsSpan(body); handled {
		return out
	}
	var requestBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &requestBody); err != nil {
		return body
	}
	input, exists := requestBody["input"]
	if !exists {
		return body
	}
	renamed, changed := apicompat.RenameDuplicateResponsesCallIDs(input)
	if !changed {
		return body
	}
	requestBody["input"] = renamed
	if inputRaw, err := marshalOpenAIUpstreamJSON(renamed); err == nil {
		if spliced, ok := spliceTopLevelJSONInputMessages(body, inputRaw, nil); ok {
			return spliced
		}
	}
	rebuilt, err := marshalOpenAIUpstreamJSON(requestBody)
	if err != nil {
		return body
	}
	return rebuilt
}

func normalizeDeepSeekResponsesRequestBody(account *Account, body []byte) []byte {
	if account != nil && account.Platform == PlatformDeepseek {
		body = stripUnsupportedDeepSeekResponseFormat(body)
	}
	// Native DeepSeek accepts stateful fields, reasoning.summary, and unique
	// opaque call IDs itself, so preserve those byte-for-byte intact. Only:
	// 1. Deterministically suffix-rename 2nd+ duplicate call_ids (and paired
	//    outputs) so migrated /v1/chat/completions sessions don't fail with
	//    400 "Duplicate value for 'tool_call_id'" (zero-alloc no-op when unique).
	// 2. Lift image parts out of tool outputs (zero-alloc no-op when absent):
	//    NewAPI-based DeepSeek /v1/responses relays serialize
	//    function_call_output.output arrays as plain text, inflating base64
	//    data URIs into hundreds of thousands of tokens while leaving the model
	//    blind to the image.
	if account != nil && account.Platform == PlatformDeepseek && account.UsesNativeCNResponses() {
		body = renameDeepSeekNativeDuplicateCallIDs(body)
		return liftDeepSeekResponsesToolOutputMedia(body)
	}
	native := account != nil && account.UsesNativeCNResponses()
	dedupe := deepSeekDuplicateCallIDRewrite(account, body)
	// The reasoning repair below is not part of "duplicate call id" cleanup, so
	// it must survive this early return: a relay body with unique call ids used
	// to skip normalisation entirely, which is why tool-heavy DeepSeek requests
	// kept failing after the placeholder work landed.
	repairReasoning := servedByDeepSeekBody(account, body)
	if !native && !dedupe && !repairReasoning {
		return body
	}
	normalized := body
	if native {
		var err error
		normalized, err = sjson.SetBytes(body, "store", false)
		if err != nil {
			return body
		}
		if stripped, err := sjson.DeleteBytes(normalized, "previous_response_id"); err == nil {
			normalized = stripped
		}
	}
	// 部分 DeepSeek 兼容中转（如 OpenCSG）的 /responses 端点启用严格 JSON
	// 解码：顶层 reasoning.summary / reasoning.generate_summary（OpenAI 的
	// 推理摘要开关）会被 400 直接拒绝（json: unknown field "summary"）。
	// 摘要意图属于目标协议没有对应字段的选项，按 CLIProxyAPI / new-api 的
	// 处理方式在转发前省略（省略即"由上游默认行为决定"，实测该上游默认仍然
	// 流式返回 reasoning_summary_text，不丢摘要内容）；只剥这两个开关字段，
	// input 里既有的 summary 历史原样保留。reasoning 里若无其它内容则整个
	// 对象一起去掉，避免空对象再触发别的校验。
	if dedupe {
		normalized = stripDeepSeekReasoningSummarySwitches(normalized)
	}

	// The passes below decode the whole body into maps; when the raw text proves
	// they would all leave it alone, skip the decode (and the garbage it makes).
	if !native && !responsesBodyMayRewrite(normalized, responsesRewriteScope{
		dedupe:          dedupe,
		reasoning:       true,
		toolOutputMedia: true,
		deepSeekAccount: account != nil && account.Platform == PlatformDeepseek,
	}) {
		return normalized
	}

	var requestBody map[string]any
	if err := decodeOpenAIJSONUseNumber(normalized, &requestBody); err != nil {
		return normalized
	}
	mediaLiftChanged := false
	otherInputChanged := false
	messagesChanged := false
	if input, exists := requestBody["input"]; exists {
		if native {
			if lifted, did := apicompat.LiftResponsesToolOutputMedia(input); did {
				input = lifted
				mediaLiftChanged = true
			}
		}
		if dedupe {
			if deduped, did := apicompat.DedupeResponsesCallIDs(input); did {
				// Only refuse the rewrite when it is what broke the pairing: an
				// input that already carried a call without its output is left to
				// upstream validation, exactly as before this guard existed.
				if !responsesCallPairsIntact(input) || responsesCallPairsIntact(deduped) {
					input = deduped
					otherInputChanged = true
				}
			}
		}
		if mediaLiftChanged || otherInputChanged {
			requestBody["input"] = input
		}
	}
	// Runs after the call-id rewrite so the dedupe keeps seeing the shape the
	// client sent; the placeholder only pads what is finally forwarded.
	// Which upstream enforces the rule is decided by the model, not by the
	// account's platform: DeepSeek is very often reached through an openai-type
	// relay, and gating on PlatformDeepseek left exactly those accounts failing.
	if input, exists := requestBody["input"]; exists && servedByDeepSeek(account, requestBody) {
		if !native {
			if lifted, did := apicompat.LiftResponsesToolOutputMedia(input); did {
				input = lifted
				requestBody["input"] = input
				mediaLiftChanged = true
			}
		}
		if fixed, did := apicompat.NormalizeResponsesReasoningForDeepSeek(input); did {
			input = fixed
			requestBody["input"] = input
			otherInputChanged = true
		}
		if injected, did := apicompat.InjectResponsesReasoningPlaceholders(input); did {
			requestBody["input"] = injected
			otherInputChanged = true
		}
	}
	if dedupe {
		if messages, ok := requestBody["messages"]; ok {
			if deduped, did := apicompat.DedupeChatToolCallIDs(messages); did {
				requestBody["messages"] = deduped
				messagesChanged = true
			}
		}
	}
	inputChanged := mediaLiftChanged || otherInputChanged
	if !inputChanged && !messagesChanged {
		return normalized
	}
	// When tool-output media lifting is the only input mutation (e.g. non-native
	// OpenAI relays serving DeepSeek), use the item-level span-preserving lifter
	// so earlier input turns stay byte-for-byte identical in addition to tools.
	if mediaLiftChanged && !otherInputChanged && !messagesChanged {
		if lifted, handled := tryLiftDeepSeekResponsesToolOutputMediaSpan(normalized); handled {
			return lifted
		}
	}
	var inputRaw, messagesRaw []byte
	spliceOK := true
	if inputChanged {
		encoded, err := marshalOpenAIUpstreamJSON(requestBody["input"])
		if err != nil {
			spliceOK = false
		} else {
			inputRaw = encoded
		}
	}
	if spliceOK && messagesChanged {
		encoded, err := marshalOpenAIUpstreamJSON(requestBody["messages"])
		if err != nil {
			spliceOK = false
		} else {
			messagesRaw = encoded
		}
	}
	if spliceOK {
		if spliced, ok := spliceTopLevelJSONInputMessages(normalized, inputRaw, messagesRaw); ok {
			return spliced
		}
	}
	rebuilt, err := marshalOpenAIUpstreamJSON(requestBody)
	if err != nil {
		return normalized
	}
	return rebuilt
}

// RewriteInboundDeepSeekCallIDs renames repeated tool call ids on the request
// that just arrived. Outbound normalize still does this again for the account
// that is actually selected.
func RewriteInboundDeepSeekCallIDs(groupPlatform, model string, body []byte) []byte {
	if !shouldRewriteInboundDeepSeekCallIDs(groupPlatform, model, body) {
		return body
	}
	// Tool-heavy bodies nearly always pass the check above, and almost none of
	// them repeat an id: prove that on the raw text instead of decoding the whole
	// body into maps first.
	if !responsesBodyMayRewrite(body, responsesRewriteScope{dedupe: true}) {
		return body
	}
	var requestBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &requestBody); err != nil {
		return body
	}
	changed := false
	if input, ok := requestBody["input"]; ok {
		if next, did := apicompat.DedupeResponsesCallIDs(input); did {
			requestBody["input"] = next
			changed = true
		}
	}
	if messages, ok := requestBody["messages"]; ok {
		if next, did := apicompat.DedupeChatToolCallIDs(messages); did {
			requestBody["messages"] = next
			changed = true
		}
	}
	if !changed {
		return body
	}
	rebuilt, err := marshalOpenAIUpstreamJSON(requestBody)
	if err != nil {
		return body
	}
	return rebuilt
}

func shouldRewriteInboundDeepSeekCallIDs(groupPlatform, model string, body []byte) bool {
	if len(body) == 0 {
		return false
	}
	trimmedModel := strings.TrimSpace(model)
	bodyModel := strings.TrimSpace(gjson.Get(jsonView(body), "model").String())
	// Native DeepSeek validates call ids itself. Keep both valid opaque ids
	// and invalid duplicate calls intact; never drop/graft client history.
	if deepSeekCallIDScope(groupPlatform, trimmedModel) || deepSeekCallIDScope("", bodyModel) {
		return false
	}
	// Explicit non-DeepSeek platforms (kimi, zhipu, minimax, grok, anthropic,
	// gemini, etc.) and explicit non-DeepSeek models (kimi-*, gpt-*, claude-*,
	// etc.) must never run DeepSeek call-id deduplication, which deletes valid
	// multi-turn tool history that reuses an id across turns.
	if !isNeutralDeepSeekAliasPlatform(groupPlatform) ||
		isExplicitNonDeepSeekModel(trimmedModel) ||
		isExplicitNonDeepSeekModel(bodyModel) {
		return false
	}
	// Neutral platform + neutral model alias can still route to a DeepSeek-backed
	// relay; keep body-shape deduping scoped strictly to those neutral requests.
	return bodyHasToolCallIDs(body)
}

func deepSeekCallIDScope(platform, model string) bool {
	if strings.EqualFold(strings.TrimSpace(platform), PlatformDeepseek) {
		return true
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(model)), "deepseek")
}

// isNeutralDeepSeekAliasPlatform reports whether platform can host an opaque
// alias that might route to a third-party DeepSeek relay (empty, openai, or
// composite). Dedicated non-DeepSeek platforms (kimi, zhipu, minimax, grok,
// anthropic, gemini, etc.) are excluded.
func isNeutralDeepSeekAliasPlatform(platform string) bool {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "", PlatformOpenAI, PlatformComposite:
		return true
	default:
		return false
	}
}

// isExplicitNonDeepSeekModel reports whether model clearly identifies a
// non-DeepSeek model family (e.g. kimi-k3.1-pro, k2.5, gpt-5, claude-*, glm-*,
// grok-*, gemini-*, minimax-*, qwen*). Opaque aliases like "some-alias" return false.
func isExplicitNonDeepSeekModel(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	if normalized == "" || strings.Contains(normalized, "deepseek") {
		return false
	}
	if p, ok := DetectModelPlatform(normalized); ok {
		return p != PlatformDeepseek
	}
	if slash := strings.LastIndexByte(normalized, '/'); slash >= 0 {
		normalized = strings.TrimSpace(normalized[slash+1:])
		if p, ok := DetectModelPlatform(normalized); ok {
			return p != PlatformDeepseek
		}
	}
	return normalized == "kimi" || strings.HasPrefix(normalized, "kimi_") ||
		normalized == "k2" || strings.HasPrefix(normalized, "k2-") || strings.HasPrefix(normalized, "k2.") ||
		strings.HasPrefix(normalized, "k2_") || strings.HasPrefix(normalized, "k2p") ||
		strings.HasPrefix(normalized, "k3-") || strings.HasPrefix(normalized, "k3.") ||
		strings.HasPrefix(normalized, "k3_") || strings.HasPrefix(normalized, "k3p") ||
		strings.HasPrefix(normalized, "qwen")
}

// deepSeekDuplicateCallIDRewrite reports whether this outbound request targets
// a non-native DeepSeek upstream that needs duplicate call_id cleanup and
// reasoning.summary switch stripping.
//
// Explicit non-DeepSeek platforms (kimi, zhipu, minimax, grok, etc.) and
// explicit non-DeepSeek models (kimi-*, gpt-*, claude-*, etc.) are excluded
// even when served through a relay whose URL happens to contain "deepseek" or
// when the body carries tool calls.
func deepSeekDuplicateCallIDRewrite(account *Account, body []byte) bool {
	model := strings.TrimSpace(gjson.Get(jsonView(body), "model").String())
	return deepSeekDuplicateCallIDRewriteForModel(account, model)
}

func deepSeekDuplicateCallIDRewriteForResolvedModel(account *Account, resolvedModel string) bool {
	resolvedModel = strings.TrimSpace(resolvedModel)
	if account == nil {
		return deepSeekCallIDScope("", resolvedModel)
	}
	if strings.EqualFold(strings.TrimSpace(account.Platform), PlatformDeepseek) {
		return true
	}
	if deepSeekCallIDScope("", resolvedModel) {
		return true
	}
	if !isNeutralDeepSeekAliasPlatform(account.Platform) {
		return false
	}
	if isExplicitNonDeepSeekModel(resolvedModel) {
		return false
	}
	base := strings.ToLower(account.GetOpenAIBaseURL() + " " + account.GetCNProtocolBaseURL(APIProtocolResponses) + " " + account.GetCNProtocolBaseURL(APIProtocolChatCompletions))
	return strings.Contains(base, "deepseek")
}

func deepSeekDuplicateCallIDRewriteForModel(account *Account, model string) bool {
	model = strings.TrimSpace(model)
	if account == nil {
		return deepSeekCallIDScope("", model)
	}
	if strings.EqualFold(strings.TrimSpace(account.Platform), PlatformDeepseek) {
		return true
	}
	mappedModel := strings.TrimSpace(account.mappedModelForRequest(model))
	if mappedModel != "" && !strings.EqualFold(mappedModel, model) {
		// An explicit account model mapping is authoritative over the client alias.
		return deepSeekDuplicateCallIDRewriteForResolvedModel(account, mappedModel)
	}
	return deepSeekDuplicateCallIDRewriteForResolvedModel(account, model)
}

// RewriteDeepSeekCallIDsForAccount deduplicates repeated tool call IDs only
// after the target account is selected, applying the account's model_mapping
// once when evaluating an inbound client alias.
func RewriteDeepSeekCallIDsForAccount(account *Account, body []byte, modelOverride ...string) []byte {
	return rewriteDeepSeekCallIDsForAccount(account, body, false, modelOverride...)
}

// RewriteDeepSeekCallIDsForForwardedAccount deduplicates repeated tool call IDs
// on an outbound body whose model has already been resolved/mapped for account,
// avoiding a second account.GetMappedModel hop on chained model mappings.
func RewriteDeepSeekCallIDsForForwardedAccount(account *Account, body []byte, forwardedModel ...string) []byte {
	return rewriteDeepSeekCallIDsForAccount(account, body, true, forwardedModel...)
}

func rewriteDeepSeekCallIDsForAccount(account *Account, body []byte, alreadyMapped bool, modelOverride ...string) []byte {
	if account == nil || len(body) == 0 {
		return body
	}
	// Native DeepSeek validates call ids itself; preserve client history intact.
	if strings.EqualFold(strings.TrimSpace(account.Platform), PlatformDeepseek) {
		return body
	}
	model := ""
	if len(modelOverride) > 0 {
		model = strings.TrimSpace(modelOverride[0])
	}
	if model == "" {
		model = strings.TrimSpace(gjson.Get(jsonView(body), "model").String())
	}
	shouldRewrite := false
	if alreadyMapped {
		shouldRewrite = deepSeekDuplicateCallIDRewriteForResolvedModel(account, model)
	} else {
		shouldRewrite = deepSeekDuplicateCallIDRewriteForModel(account, model)
	}
	if !shouldRewrite {
		return body
	}
	if !responsesBodyMayRewrite(body, responsesRewriteScope{dedupe: true}) {
		return body
	}
	var requestBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &requestBody); err != nil {
		return body
	}
	changed := false
	if input, ok := requestBody["input"]; ok {
		if next, did := apicompat.DedupeResponsesCallIDs(input); did {
			if !responsesCallPairsIntact(input) || responsesCallPairsIntact(next) {
				requestBody["input"] = next
				changed = true
			}
		}
	}
	if messages, ok := requestBody["messages"]; ok {
		if next, did := apicompat.DedupeChatToolCallIDs(messages); did {
			requestBody["messages"] = next
			changed = true
		}
	}
	if !changed {
		return body
	}
	rebuilt, err := marshalOpenAIUpstreamJSON(requestBody)
	if err != nil {
		return body
	}
	return rebuilt
}

// bodyHasToolCallIDs reports whether the body carries any responses-style
// call_id or chat-style tool_calls. Checked before the (comparatively
// expensive) decode so clean bodies stay cheap.
func bodyHasToolCallIDs(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	return bytes.Contains(body, []byte(`"call_id"`)) || bytes.Contains(body, []byte(`"tool_calls"`))
}

func trimOpenAIEncryptedReasoningItems(reqBody map[string]any) bool {
	return trimOpenAIEncryptedInputItems(reqBody, true)
}

// trimOpenAIEncryptedReasoningContentItems strips encrypted reasoning fields while
// preserving native compaction items. Account-failover attempts use this variant:
// native compaction can be the only persisted representation of earlier history,
// so it is dropped only by the reactive invalid_encrypted_content retry after the
// upstream proves it cannot be hydrated.
func trimOpenAIEncryptedReasoningContentItems(reqBody map[string]any) bool {
	return trimOpenAIEncryptedInputItems(reqBody, false)
}

func trimOpenAIEncryptedInputItems(reqBody map[string]any, dropCompaction bool) bool {
	if len(reqBody) == 0 {
		return false
	}

	inputValue, has := reqBody["input"]
	if !has {
		return false
	}

	var recoveryBudget *syntheticCompactionRecoveryBudget
	if dropCompaction {
		recoveryBudget = newSyntheticCompactionRecoveryBudget()
	}

	switch input := inputValue.(type) {
	case []any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			nextItem, itemChanged, keep := sanitizeEncryptedReasoningInputItemWithBudget(item, dropCompaction, recoveryBudget)
			if itemChanged {
				changed = true
			}
			if !keep {
				continue
			}
			filtered = append(filtered, nextItem)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case []map[string]any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			nextItem, itemChanged, keep := sanitizeEncryptedReasoningInputItemWithBudget(item, dropCompaction, recoveryBudget)
			if itemChanged {
				changed = true
			}
			if !keep {
				continue
			}
			nextMap, ok := nextItem.(map[string]any)
			if !ok {
				filtered = append(filtered, item)
				continue
			}
			filtered = append(filtered, nextMap)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case map[string]any:
		nextItem, changed, keep := sanitizeEncryptedReasoningInputItemWithBudget(input, dropCompaction, recoveryBudget)
		if !changed {
			return false
		}
		if !keep {
			delete(reqBody, "input")
			return true
		}
		nextMap, ok := nextItem.(map[string]any)
		if !ok {
			return false
		}
		reqBody["input"] = nextMap
		return true
	default:
		return false
	}
}

func sanitizeEncryptedReasoningInputItem(item any, dropCompaction bool) (next any, changed bool, keep bool) {
	return sanitizeEncryptedReasoningInputItemWithBudget(item, dropCompaction, nil)
}

func sanitizeEncryptedReasoningInputItemWithBudget(item any, dropCompaction bool, budget *syntheticCompactionRecoveryBudget) (next any, changed bool, keep bool) {
	inputItem, ok := item.(map[string]any)
	if !ok {
		return item, false, true
	}

	itemType, _ := inputItem["type"].(string)
	switch strings.TrimSpace(itemType) {
	case "compaction", "compaction_summary":
		if !dropCompaction {
			return item, false, true
		}
		if encrypted, hasEncrypted := inputItem["encrypted_content"]; hasEncrypted {
			if encryptedStr, ok := encrypted.(string); ok {
				if summary, recovered := decodeOpenAISyntheticCompactionSummaryWithBudget(encryptedStr, budget); recovered {
					return buildOpenAISyntheticCompactionRecoveryItem(summary), true, true
				}
			}
			return nil, true, false
		}
		return item, false, true
	case "reasoning":
	default:
		return item, false, true
	}

	if _, has := inputItem["encrypted_content"]; has {
		delete(inputItem, "encrypted_content")
		changed = true
	}

	// xAI 422: "content": null 导致 untagged enum 反序列化失败
	if v, has := inputItem["content"]; has && v == nil {
		delete(inputItem, "content")
		changed = true
	}

	if !changed {
		return item, false, true
	}
	if len(inputItem) == 1 {
		return nil, true, false
	}
	return inputItem, true, true
}

// trimOpenAIEncryptedContentParts removes provider-bound encrypted content
// fragments from Responses input items. Codex multi-agent messages
// (agent_message, item ids such as amsg_*) carry opaque ciphertext as content[]
// parts of type "encrypted_content" instead of item-level
// reasoning.encrypted_content, so sanitizeEncryptedReasoningInputItem never sees
// them. Plaintext parts, tool calls and tool outputs are preserved; an item whose
// content becomes empty is removed so the input stays structurally valid.
func trimOpenAIEncryptedContentParts(reqBody map[string]any) bool {
	if len(reqBody) == 0 {
		return false
	}
	inputValue, has := reqBody["input"]
	if !has {
		return false
	}

	switch input := inputValue.(type) {
	case []any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			nextItem, itemChanged, keep := trimOpenAIEncryptedContentPartInputItem(item)
			if itemChanged {
				changed = true
			}
			if !keep {
				continue
			}
			filtered = append(filtered, nextItem)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case []map[string]any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			nextItem, itemChanged, keep := trimOpenAIEncryptedContentPartInputItem(item)
			if itemChanged {
				changed = true
			}
			if !keep {
				continue
			}
			nextMap, ok := nextItem.(map[string]any)
			if !ok {
				filtered = append(filtered, item)
				continue
			}
			filtered = append(filtered, nextMap)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case map[string]any:
		nextItem, changed, keep := trimOpenAIEncryptedContentPartInputItem(input)
		if !changed {
			return false
		}
		if !keep {
			delete(reqBody, "input")
			return true
		}
		nextMap, ok := nextItem.(map[string]any)
		if !ok {
			return false
		}
		reqBody["input"] = nextMap
		return true
	default:
		return false
	}
}

func trimOpenAIEncryptedContentPartInputItem(item any) (next any, changed bool, keep bool) {
	inputItem, ok := item.(map[string]any)
	if !ok {
		return item, false, true
	}
	content, has := inputItem["content"]
	if !has {
		return item, false, true
	}
	switch parts := content.(type) {
	case []any:
		filtered := parts[:0]
		dropped := false
		for _, part := range parts {
			if isOpenAIEncryptedContentPart(part) {
				dropped = true
				continue
			}
			filtered = append(filtered, part)
		}
		if !dropped {
			return item, false, true
		}
		if len(filtered) == 0 {
			return nil, true, false
		}
		inputItem["content"] = filtered
		return inputItem, true, true
	case []map[string]any:
		filtered := parts[:0]
		dropped := false
		for _, part := range parts {
			if isOpenAIEncryptedContentPart(part) {
				dropped = true
				continue
			}
			filtered = append(filtered, part)
		}
		if !dropped {
			return item, false, true
		}
		if len(filtered) == 0 {
			return nil, true, false
		}
		inputItem["content"] = filtered
		return inputItem, true, true
	case map[string]any:
		if !isOpenAIEncryptedContentPart(parts) {
			return item, false, true
		}
		return nil, true, false
	default:
		return item, false, true
	}
}

func isOpenAIEncryptedContentPart(part any) bool {
	partMap, ok := part.(map[string]any)
	if !ok {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(stringValue(partMap["type"])), "encrypted_content")
}

// stripOpenAIUnhydratableEncryptedContent removes every encrypted-content carrier
// after the upstream rejected the payload with invalid_encrypted_content:
// reasoning.encrypted_content, compaction/compaction_summary items, and
// encrypted content[] fragments. Plaintext parts, tool calls and tool outputs are
// preserved.
func stripOpenAIUnhydratableEncryptedContent(reqBody map[string]any) bool {
	trimmedReasoning := trimOpenAIEncryptedReasoningItems(reqBody)
	trimmedParts := trimOpenAIEncryptedContentParts(reqBody)
	return trimmedReasoning || trimmedParts
}

// stripOpenAIUnhydratableEncryptedContentForError strips only the upstream-named
// cmp_* or rs_* item when upstreamMsg identifies it and it is present in input,
// preserving other healthy encrypted reasoning/compaction items (#9391). When no
// specific ID is named or the ID is absent (for example already stripped on
// OAuth), it falls back to stripOpenAIUnhydratableEncryptedContent.
func stripOpenAIUnhydratableEncryptedContentForError(reqBody map[string]any, upstreamMsg string) bool {
	if targetID := extractOpenAIInvalidEncryptedItemID(upstreamMsg); targetID != "" {
		if stripOpenAIEncryptedContentItemByID(reqBody, targetID, false) {
			return true
		}
	}
	return stripOpenAIUnhydratableEncryptedContent(reqBody)
}

func stripOpenAIEncryptedContentItemByID(reqBody map[string]any, targetID string, dropReasoningWhole bool) bool {
	if len(reqBody) == 0 || targetID == "" {
		return false
	}
	inputValue, has := reqBody["input"]
	if !has {
		return false
	}
	recoveryBudget := newSyntheticCompactionRecoveryBudget()
	stripOne := func(item any) (next any, changed bool, keep bool) {
		inputItem, ok := item.(map[string]any)
		if !ok || strings.TrimSpace(stringValue(inputItem["id"])) != targetID {
			return item, false, true
		}
		if dropReasoningWhole && isOpenAIEncryptedReasoningInputItem(inputItem) {
			return nil, true, false
		}
		nextItem, itemChanged, itemKeep := sanitizeEncryptedReasoningInputItemWithBudget(inputItem, true, recoveryBudget)
		if itemChanged {
			return nextItem, true, itemKeep
		}
		return trimOpenAIEncryptedContentPartInputItem(inputItem)
	}
	switch input := inputValue.(type) {
	case []any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			nextItem, itemChanged, keep := stripOne(item)
			if itemChanged {
				changed = true
			}
			if !keep {
				continue
			}
			filtered = append(filtered, nextItem)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case []map[string]any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			nextItem, itemChanged, keep := stripOne(item)
			if itemChanged {
				changed = true
			}
			if !keep {
				continue
			}
			nextMap, ok := nextItem.(map[string]any)
			if !ok {
				filtered = append(filtered, item)
				continue
			}
			filtered = append(filtered, nextMap)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case map[string]any:
		nextItem, changed, keep := stripOne(input)
		if !changed {
			return false
		}
		if !keep {
			delete(reqBody, "input")
			return true
		}
		nextMap, ok := nextItem.(map[string]any)
		if !ok {
			return false
		}
		reqBody["input"] = nextMap
		return true
	default:
		return false
	}
}

// SanitizeOpenAIAccountFailoverEncryptedContent derives a failover attempt body
// for an account that cannot be shown to own the client-supplied encrypted
// history. It removes only account-bound encrypted payloads: reasoning
// encrypted_content (the item skeleton, id and summary are kept) and content[]
// parts of type "encrypted_content" (Codex agent_message / amsg_* items). Native
// compaction items are preserved because they can be the only persisted
// representation of earlier history; the reactive invalid_encrypted_content retry
// removes them only after the upstream proves they cannot be hydrated.
//
// The input slice is never mutated; a distinct body is returned only when
// changed is true.
func SanitizeOpenAIAccountFailoverEncryptedContent(body []byte) (sanitized []byte, changed bool, err error) {
	if len(body) == 0 || !openAIRequestBodyHasAccountBoundEncryptedContent(body) {
		return body, false, nil
	}
	var decoded map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &decoded); err != nil {
		return body, false, fmt.Errorf("decode account-failover body: %w", err)
	}
	strippedReasoning := trimOpenAIEncryptedReasoningContentItems(decoded)
	strippedParts := trimOpenAIEncryptedContentParts(decoded)
	if !strippedReasoning && !strippedParts {
		return body, false, nil
	}
	out, marshalErr := marshalOpenAIUpstreamJSON(decoded)
	if marshalErr != nil {
		return body, false, fmt.Errorf("serialize account-failover body: %w", marshalErr)
	}
	return out, true, nil
}

var openAIEncryptedContentNeedle = []byte("encrypted_content")

// openAIRequestBodyHasAccountBoundEncryptedContent reports whether any input item
// carries account-bound encrypted payload, avoiding a decode on the common path.
func openAIRequestBodyHasAccountBoundEncryptedContent(body []byte) bool {
	if !containsASCIIFold(body, openAIEncryptedContentNeedle) && !bytes.Contains(body, []byte(`\u`)) {
		return false
	}
	input := parseRawJSONView(body).Get("input")
	if !input.Exists() {
		return false
	}
	checkItem := func(item gjson.Result) bool {
		if !item.IsObject() {
			return false
		}
		if strings.TrimSpace(item.Get("type").String()) == "reasoning" && item.Get("encrypted_content").Exists() {
			return true
		}
		content := item.Get("content")
		if content.IsArray() {
			found := false
			content.ForEach(func(_, part gjson.Result) bool {
				if strings.EqualFold(strings.TrimSpace(part.Get("type").String()), "encrypted_content") {
					found = true
					return false
				}
				return true
			})
			return found
		}
		return content.IsObject() && strings.EqualFold(strings.TrimSpace(content.Get("type").String()), "encrypted_content")
	}
	if input.IsArray() {
		found := false
		input.ForEach(func(_, item gjson.Result) bool {
			if checkItem(item) {
				found = true
				return false
			}
			return true
		})
		return found
	}
	return checkItem(input)
}

// SanitizeOpenAICrossModeFailoverReasoning derives a failover attempt body from
// the canonical request body by dropping provider-specific encrypted reasoning
// input items in full (encrypted_content plus the coupled id/summary shape).
//
// This is the proactive counterpart to the reactive same-account
// invalid_encrypted_content recovery in Forward: when a failover switches from an
// OpenAI passthrough account (which forwards upstream-native encrypted reasoning,
// e.g. Kiro) to a non-passthrough account (e.g. Bedrock Mantle) that rejects the
// provider-specific reasoning IDs/shape, the whole reasoning item must go before
// the request reaches the new upstream. Unlike trimOpenAIEncryptedReasoningItems,
// which only strips the encrypted_content / null-content fields while preserving
// the reasoning item's id and summary, this drops the entire item.
//
// The input slice is treated as immutable and is never mutated; a distinct slice
// is returned only when changed is true.
func SanitizeOpenAICrossModeFailoverReasoning(body []byte) (sanitized []byte, changed bool, err error) {
	if len(body) == 0 {
		return body, false, nil
	}
	if !gjson.GetBytes(body, "input").Exists() {
		return body, false, nil
	}
	var decoded map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &decoded); err != nil {
		return body, false, fmt.Errorf("decode cross-mode failover body: %w", err)
	}
	if !dropOpenAIEncryptedReasoningInputItems(decoded) {
		return body, false, nil
	}
	out, marshalErr := marshalOpenAIUpstreamJSON(decoded)
	if marshalErr != nil {
		return body, false, fmt.Errorf("serialize cross-mode failover body: %w", marshalErr)
	}
	return out, true, nil
}

// dropOpenAIEncryptedReasoningInputItems removes reasoning input items that carry
// provider-specific encrypted_content in full — including their coupled id and
// summary — and reports whether anything changed. Contrast with
// trimOpenAIEncryptedReasoningItems, which only strips fields while keeping the
// reasoning item skeleton.
func dropOpenAIEncryptedReasoningInputItems(reqBody map[string]any) bool {
	if len(reqBody) == 0 {
		return false
	}
	inputValue, has := reqBody["input"]
	if !has {
		return false
	}
	switch input := inputValue.(type) {
	case []any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			if isOpenAIEncryptedReasoningInputItem(item) {
				changed = true
				continue
			}
			filtered = append(filtered, item)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case []map[string]any:
		filtered := input[:0]
		changed := false
		for _, item := range input {
			if isOpenAIEncryptedReasoningInputItem(item) {
				changed = true
				continue
			}
			filtered = append(filtered, item)
		}
		if !changed {
			return false
		}
		if len(filtered) == 0 {
			delete(reqBody, "input")
			return true
		}
		reqBody["input"] = filtered
		return true
	case map[string]any:
		if isOpenAIEncryptedReasoningInputItem(input) {
			delete(reqBody, "input")
			return true
		}
		return false
	default:
		return false
	}
}

func isOpenAIEncryptedReasoningInputItem(item any) bool {
	inputItem, ok := item.(map[string]any)
	if !ok {
		return false
	}
	if itemType, _ := inputItem["type"].(string); strings.TrimSpace(itemType) != "reasoning" {
		return false
	}
	_, has := inputItem["encrypted_content"]
	return has
}

// IsOpenAIResponsesCompactPath reports whether the request targets the legacy
// /responses/compact endpoint, including its forwardable subpaths.
func IsOpenAIResponsesCompactPath(c *gin.Context) bool {
	return isOpenAIResponsesCompactPath(c)
}

func OpenAICompactSessionSeedKeyForTest() string {
	return openAICompactSessionSeedKey
}

func NormalizeOpenAICompactRequestBodyForTest(body []byte) ([]byte, bool, error) {
	return normalizeOpenAICompactRequestBody(body)
}

func isOpenAIResponsesCompactPath(c *gin.Context) bool {
	suffix := strings.TrimSpace(openAIResponsesRequestPathSuffix(c))
	return suffix == "/compact" || strings.HasPrefix(suffix, "/compact/")
}

func normalizeOpenAICompactRequestBody(body []byte) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	normalized := []byte(`{}`)
	// Keep the current Codex /compact schema while still dropping request-scoped
	// fields such as prompt_cache_key, store, and stream.
	for _, field := range []string{
		"model",
		"input",
		"instructions",
		"tools",
		"parallel_tool_calls",
		"reasoning",
		"service_tier",
		"text",
		"previous_response_id",
	} {
		value := gjson.GetBytes(body, field)
		if !value.Exists() {
			continue
		}
		next, err := sjson.SetRawBytes(normalized, field, []byte(value.Raw))
		if err != nil {
			return body, false, fmt.Errorf("normalize compact body %s: %w", field, err)
		}
		normalized = next
	}
	if next, removed, err := normalizeOpenAIParallelToolCallsWithoutTools(nil, normalized, false); err != nil {
		return body, false, err
	} else if removed {
		normalized = next
	}

	if bytes.Equal(bytes.TrimSpace(body), bytes.TrimSpace(normalized)) {
		return body, false, nil
	}
	return normalized, true, nil
}

func normalizeOpenAIParallelToolCallsWithoutTools(c *gin.Context, body []byte, responsesLite bool) ([]byte, bool, error) {
	if responsesLite {
		return body, false, nil
	}
	parallel := RequestBodyTop(c, body).Get("parallel_tool_calls")
	if !parallel.Exists() {
		return body, false, nil
	}
	if openAIRequestBodyHasTools(c, body) {
		return body, false, nil
	}
	normalized, err := sjson.DeleteBytes(body, "parallel_tool_calls")
	if err != nil {
		return body, false, fmt.Errorf("normalize parallel_tool_calls without tools: %w", err)
	}
	return normalized, true, nil
}

func gjsonArrayNonEmpty(arr gjson.Result) bool {
	if !arr.IsArray() {
		return false
	}
	nonEmpty := false
	arr.ForEach(func(_, _ gjson.Result) bool {
		nonEmpty = true
		return false
	})
	return nonEmpty
}

// openAIRequestBodyHasTools 同时识别顶层 tools 和 input[].additional_tools（含单对象 input 兼容）。
func openAIRequestBodyHasTools(c *gin.Context, body []byte) bool {
	top := RequestBodyTop(c, body)
	if gjsonArrayNonEmpty(top.Get("tools")) {
		return true
	}
	input := top.Get("input")
	if !input.Exists() || !jsonMayContainText(input.Raw, "additional_tools") {
		return false
	}
	checkItem := func(item gjson.Result) bool {
		if strings.TrimSpace(item.Get("type").String()) != "additional_tools" {
			return false
		}
		return gjsonArrayNonEmpty(item.Get("tools"))
	}
	if !input.IsArray() {
		return checkItem(input)
	}
	found := false
	input.ForEach(func(_, item gjson.Result) bool {
		if checkItem(item) {
			found = true
			return false
		}
		return true
	})
	return found
}

// accountResolvesToOfficialOpenAIEndpoint reports whether the account's resolved
// OpenAI upstream is OpenAI's own endpoint. Replayed visible reasoning content
// must be stripped only there: compatible providers may require the raw
// reasoning_text content that OpenAI rejects.
//
// GetOpenAIBaseURL never returns "" for a PlatformOpenAI API Key account: it
// falls back to the official domain. An empty result only occurs for
// multi-protocol accounts without a provider profile, and every call site runs
// after the account.IsOpenAI() check, so nil, empty, and unparsable base URLs
// are conservatively treated as official to preserve the legacy behavior.
func accountResolvesToOfficialOpenAIEndpoint(account *Account) bool {
	if account == nil {
		return true
	}
	if account.IsOpenAIOAuthLike() {
		return true
	}
	base := strings.TrimSpace(account.GetOpenAIBaseURL())
	if base == "" {
		return true
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSuffix(parsed.Hostname(), "."), "api.openai.com")
}

// normalizeOpenAIResponsesReasoningContentReplay removes non-portable
// reasoning.content arrays before history is sent to a real OpenAI Responses
// endpoint. Compatible providers may return visible reasoning blocks there,
// while OpenAI accepts only an empty array when the item is replayed.
//
// Keep the reasoning item and its portable fields (summary, encrypted_content,
// ids, and opaque extensions). Callers scope this normalization to OpenAI
// destinations; compatible providers may still consume their own content.
func normalizeOpenAIResponsesReasoningContentReplay(body []byte) ([]byte, bool, error) {
	return normalizeOpenAIResponsesReasoningContentReplayCtx(nil, body)
}

func normalizeOpenAIResponsesReasoningContentReplayCtx(c *gin.Context, body []byte) ([]byte, bool, error) {
	if len(body) == 0 || ((!bytes.Contains(body, []byte("reasoning")) || !bytes.Contains(body, []byte("content"))) && !bytes.Contains(body, []byte(`\u`))) {
		return body, false, nil
	}
	needsNormalization := false
	if idx := RequestBodyTop(c, body).responsesInput(); idx != nil && idx.usable {
		if !idx.isArray || !idx.hasReasoningNonEmptyContent {
			return body, false, nil
		}
		needsNormalization = true
	} else if inputStart, inputEnd, isArray, ok := locateJSONInputArraySpan(c, body); ok {
		if !isArray {
			return body, false, nil
		}
		elemOK := jsonForEachElementSpan(body, inputStart, inputEnd, func(elemStart, elemEnd int) bool {
			if body[elemStart] != '{' {
				return true
			}
			elem := jsonView(body[elemStart:elemEnd])
			if (!strings.Contains(elem, "reasoning") || !strings.Contains(elem, "content")) && !strings.Contains(elem, `\u`) {
				return true
			}
			var typeRaw string
			var hasType, hasContent bool
			var contentStart, contentEnd int
			memberOK := jsonForEachMemberSpan(body, elemStart, elemEnd, func(key string, valStart, valEnd, _, _ int) bool {
				switch key {
				case "type":
					if !hasType {
						typeRaw = jsonView(body[valStart:valEnd])
						hasType = true
					}
				case "content":
					if !hasContent {
						contentStart, contentEnd = valStart, valEnd
						hasContent = true
					}
				}
				return !hasType || !hasContent
			})
			if !memberOK {
				item := gjson.Parse(elem)
				if strings.TrimSpace(item.Get("type").String()) != "reasoning" {
					return true
				}
				content := item.Get("content")
				if content.IsArray() && len(content.Array()) > 0 {
					needsNormalization = true
					return false
				}
				return true
			}
			if !hasType || strings.TrimSpace(extractJSONMemberString(typeRaw, false)) != "reasoning" {
				return true
			}
			if hasContent && body[contentStart] == '[' && jsonSpanArrayNonEmpty(body, contentStart, contentEnd) {
				needsNormalization = true
				return false
			}
			return true
		})
		if !elemOK && !needsNormalization {
			gjson.Parse(jsonView(body[inputStart:inputEnd])).ForEach(func(_, item gjson.Result) bool {
				if strings.TrimSpace(item.Get("type").String()) != "reasoning" {
					return true
				}
				content := item.Get("content")
				if content.IsArray() && len(content.Array()) > 0 {
					needsNormalization = true
					return false
				}
				return true
			})
		}
	} else {
		input := parseRawJSONView(body).Get("input")
		if !input.IsArray() {
			return body, false, nil
		}
		input.ForEach(func(_, item gjson.Result) bool {
			if strings.TrimSpace(item.Get("type").String()) != "reasoning" {
				return true
			}
			content := item.Get("content")
			if content.IsArray() && len(content.Array()) > 0 {
				needsNormalization = true
				return false
			}
			return true
		})
	}
	if !needsNormalization {
		return body, false, nil
	}

	var reqBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &reqBody); err != nil {
		return body, false, fmt.Errorf("normalize OpenAI reasoning content replay: %w", err)
	}
	items, ok := reqBody["input"].([]any)
	if !ok {
		return body, false, nil
	}
	changed := false
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok || strings.TrimSpace(firstNonEmptyString(item["type"])) != "reasoning" {
			continue
		}
		content, ok := item["content"].([]any)
		if !ok || len(content) == 0 {
			continue
		}
		delete(item, "content")
		changed = true
	}
	if !changed {
		return body, false, nil
	}
	normalized, err := marshalOpenAIUpstreamJSON(reqBody)
	if err != nil {
		return body, false, fmt.Errorf("serialize normalized OpenAI reasoning content replay: %w", err)
	}
	return normalized, true, nil
}

func normalizeOpenAIAPIKeyStoreFalseReasoningReplay(c *gin.Context, body []byte, knownStoreFalse bool) ([]byte, bool, error) {
	top := RequestBodyTop(c, body)
	if !knownStoreFalse && top.Get("store").Type != gjson.False {
		return body, false, nil
	}

	var (
		rootKeysBuf [16]string
		rootKeys    = rootKeysBuf[:0]
		rootKeysMap map[string]struct{}
		rootDup     bool
		inputRaw    string
		hasInput    bool
	)
	rootOK := jsonForEachMember(jsonView(body), func(key, val string) bool {
		if rootKeysMap != nil {
			if _, exists := rootKeysMap[key]; exists {
				rootDup = true
				return false
			}
			rootKeysMap[key] = struct{}{}
		} else if slices.Contains(rootKeys, key) {
			rootDup = true
			return false
		} else if len(rootKeys) < len(rootKeysBuf) {
			rootKeys = append(rootKeys, key)
		} else {
			rootKeysMap = make(map[string]struct{}, len(rootKeys)+8)
			for _, k := range rootKeys {
				rootKeysMap[k] = struct{}{}
			}
			rootKeysMap[key] = struct{}{}
		}
		if key == "input" && !hasInput {
			inputRaw = val
			hasInput = true
		}
		return true
	})
	if !rootOK || rootDup {
		return normalizeOpenAIAPIKeyStoreFalseReasoningReplayDecoded(body, knownStoreFalse)
	}
	if !hasInput || len(inputRaw) == 0 || inputRaw[0] != '[' {
		return body, false, nil
	}
	bodyValid := false
	if top.idx != nil {
		bodyValid = top.Valid()
	} else {
		bodyValid = validJSON(body)
	}
	if !bodyValid || !utf8.Valid(body) {
		return normalizeOpenAIAPIKeyStoreFalseReasoningReplayDecoded(body, knownStoreFalse)
	}

	// Only reasoning metadata needs rewriting. Keep items slice nil while nothing
	// changes so no-op requests incur zero heap allocations.
	var (
		items          []string
		itemBuf        []byte
		unchangedCount int
		changed        bool
		fallback       bool
	)

	ensureItems := func() {
		if items != nil {
			return
		}
		items = make([]string, 0, unchangedCount+4)
		if unchangedCount > 0 {
			kept := 0
			jsonForEachElement(inputRaw, func(prevElem string) bool {
				items = append(items, prevElem)
				kept++
				return kept < unchangedCount
			})
		}
	}

	walkOK := jsonForEachElement(inputRaw, func(elem string) bool {
		if len(elem) == 0 || elem[0] != '{' {
			if !changed {
				unchangedCount++
			} else {
				items = append(items, elem)
			}
			return true
		}

		var (
			itemKeysBuf [16]string
			itemKeys    = itemKeysBuf[:0]
			itemKeysMap map[string]struct{}
			typRaw      string
			idRaw       string
			encRaw      string
			summaryRaw  string
			hasSummary  bool
			hasCallID   bool
		)
		itemOK := jsonForEachMember(elem, func(k, v string) bool {
			if itemKeysMap != nil {
				if _, exists := itemKeysMap[k]; exists {
					fallback = true
					return false
				}
				itemKeysMap[k] = struct{}{}
			} else if slices.Contains(itemKeys, k) {
				fallback = true
				return false
			} else if len(itemKeys) < len(itemKeysBuf) {
				itemKeys = append(itemKeys, k)
			} else {
				itemKeysMap = make(map[string]struct{}, len(itemKeys)+8)
				for _, ik := range itemKeys {
					itemKeysMap[ik] = struct{}{}
				}
				itemKeysMap[k] = struct{}{}
			}
			switch k {
			case "type":
				if typRaw == "" {
					typRaw = v
				}
			case "id":
				if idRaw == "" {
					idRaw = v
				}
			case "encrypted_content":
				if encRaw == "" {
					encRaw = v
				}
			case "summary":
				if !hasSummary {
					summaryRaw = v
					hasSummary = true
				}
			case "call_id":
				hasCallID = true
			}
			return true
		})
		if !itemOK || fallback {
			fallback = true
			return false
		}

		typ := strings.TrimSpace(jsonAnyRawStringValue(typRaw))
		id := strings.TrimSpace(jsonAnyRawStringValue(idRaw))
		encNonEmpty := false
		if len(encRaw) > 0 && encRaw[0] == '"' {
			if s, ok := jsonPlainString(encRaw); ok {
				encNonEmpty = strings.TrimSpace(s) != ""
			} else {
				encNonEmpty = strings.TrimSpace(jsonRawStringValue(encRaw)) != ""
			}
		}
		if (typ == "reasoning" && !encNonEmpty) ||
			(typ == "item_reference" && strings.HasPrefix(id, "rs_")) {
			if !changed {
				ensureItems()
				changed = true
			}
			return true
		}

		stripID := typ == "reasoning" && strings.HasPrefix(id, "rs_")
		addSummary := typ == "reasoning" && (!hasSummary || summaryRaw == "null")
		stripCallID := shouldStripOpenAIResponsesNonPairCallID(typ) && hasCallID
		if !stripID && !addSummary && !stripCallID {
			if !changed {
				unchangedCount++
			} else {
				items = append(items, elem)
			}
			return true
		}

		// Rewrite the reasoning/call item via byte-spans so large encrypted_content
		// payloads are copied verbatim without decoding into map[string]any.
		elemBytes := unsafe.Slice(unsafe.StringData(elem), len(elem))
		itemBuf = append(itemBuf[:0], '{')
		firstMember := true
		summaryWritten := false
		rewroteOK := jsonForEachMemberSpan(elemBytes, 0, len(elemBytes), func(k string, _, _, memberStart, memberEnd int) bool {
			if stripID && k == "id" {
				return true
			}
			if stripCallID && k == "call_id" {
				return true
			}
			if !firstMember {
				itemBuf = append(itemBuf, ',')
			}
			firstMember = false
			if addSummary && k == "summary" {
				itemBuf = append(itemBuf, `"summary":[]`...)
				summaryWritten = true
				return true
			}
			itemBuf = append(itemBuf, elemBytes[memberStart:memberEnd]...)
			return true
		})
		if !rewroteOK {
			fallback = true
			return false
		}
		if addSummary && !summaryWritten {
			if !firstMember {
				itemBuf = append(itemBuf, ',')
			}
			itemBuf = append(itemBuf, `"summary":[]`...)
		}
		itemBuf = append(itemBuf, '}')
		if !changed {
			ensureItems()
			changed = true
		}
		items = append(items, string(itemBuf))
		return true
	})

	if !walkOK || fallback {
		return normalizeOpenAIAPIKeyStoreFalseReasoningReplayDecoded(body, knownStoreFalse)
	}
	if !changed {
		return body, false, nil
	}
	inputStart := int(uintptr(unsafe.Pointer(unsafe.StringData(inputRaw))) - uintptr(unsafe.Pointer(unsafe.SliceData(body))))
	return replaceOpenAIRawInputSpan(body, inputStart, inputStart+len(inputRaw), items), true, nil
}

// Preserve the decoder's handling of unusual or duplicate-key input objects.
func normalizeOpenAIAPIKeyStoreFalseReasoningReplayDecoded(body []byte, knownStoreFalse bool) ([]byte, bool, error) {
	if !knownStoreFalse && gjson.GetBytes(body, "store").Type != gjson.False {
		return body, false, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, false, nil
	}

	var reqBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &reqBody); err != nil {
		return body, false, fmt.Errorf("normalize API-key store=false reasoning replay: %w", err)
	}
	items, ok := reqBody["input"].([]any)
	if !ok {
		return body, false, nil
	}
	filtered := make([]any, 0, len(items))
	changed := false
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			filtered = append(filtered, rawItem)
			continue
		}
		typ := strings.TrimSpace(firstNonEmptyString(item["type"]))
		id := strings.TrimSpace(firstNonEmptyString(item["id"]))
		switch typ {
		case "reasoning":
			encryptedContent, hasEncryptedContent := item["encrypted_content"].(string)
			if !hasEncryptedContent || strings.TrimSpace(encryptedContent) == "" {
				changed = true
				continue
			}
			if strings.HasPrefix(id, "rs_") {
				delete(item, "id")
				changed = true
			}
			if summary, ok := item["summary"]; !ok || summary == nil {
				item["summary"] = []any{}
				changed = true
			}
		case "item_reference":
			if strings.HasPrefix(id, "rs_") {
				changed = true
				continue
			}
		}
		if shouldStripOpenAIResponsesNonPairCallID(typ) {
			if _, hasCallID := item["call_id"]; hasCallID {
				delete(item, "call_id")
				changed = true
			}
		}
		filtered = append(filtered, item)
	}
	if !changed {
		return body, false, nil
	}
	reqBody["input"] = filtered
	normalized, err := marshalOpenAIUpstreamJSON(reqBody)
	if err != nil {
		return body, false, fmt.Errorf("serialize API-key store=false reasoning replay: %w", err)
	}
	return normalized, true, nil
}

func normalizeOpenAICodexCompactReasoningEffortForAccount(c *gin.Context, account *Account, body []byte) ([]byte, bool, error) {
	if account == nil || !account.IsOpenAIOAuthLike() || !isOpenAIResponsesCompactPath(c) {
		return body, false, nil
	}

	requestedModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	effectiveModel := account.mappedModelForRequest(requestedModel)
	return normalizeOpenAICodexCompactReasoningEffort(body, effectiveModel)
}

func normalizeOpenAICodexCompactReasoningEffort(body []byte, effectiveModel string) ([]byte, bool, error) {
	if !isOpenAIGPT56Model(effectiveModel) ||
		!strings.EqualFold(strings.TrimSpace(gjson.GetBytes(body, "reasoning.effort").String()), "max") {
		return body, false, nil
	}

	// Codex Ultra 在客户端编排层会下发 max；ChatGPT compact 端点目前只接受到
	// xhigh。这里只降级 OpenAI OAuth 的 GPT-5.6 compact 子请求，普通 Responses、
	// API Key 请求和其他平台的 OAuth 请求保留 max。
	normalized, err := sjson.SetBytes(body, "reasoning.effort", "xhigh")
	if err != nil {
		return body, false, fmt.Errorf("normalize codex compact reasoning effort: %w", err)
	}
	return normalized, true, nil
}

func resolveOpenAICompactSessionID(c *gin.Context) string {
	if c != nil {
		if sessionID := strings.TrimSpace(c.GetHeader("session_id")); sessionID != "" {
			return sessionID
		}
		if conversationID := strings.TrimSpace(c.GetHeader("conversation_id")); conversationID != "" {
			return conversationID
		}
		if seed, ok := c.Get(openAICompactSessionSeedKey); ok {
			if seedStr, ok := seed.(string); ok && strings.TrimSpace(seedStr) != "" {
				return strings.TrimSpace(seedStr)
			}
		}
	}
	return uuid.NewString()
}

// openAIResponsesRequestPathSuffix 返回可拼接到上游 /responses URL 后面的子路径。
// 不可转发的子路径返回空串（退化为裸 /responses）；真正的拒绝由入口守卫
// IsForwardableOpenAIResponsesRequestPath 负责。这样即便将来新增路由漏挂守卫，
// 拼进上游 URL 的也只会是合规片段。
func openAIResponsesRequestPathSuffix(c *gin.Context) string {
	suffix, ok := sanitizedUpstreamPathSuffix(rawOpenAIResponsesRequestPathSuffix(c))
	if !ok {
		return ""
	}
	return suffix
}

// IsForwardableOpenAIResponsesRequestPath 判断入站请求携带的 /responses 子路径
// 是否可以安全转发。路由层用它在鉴权后、调度前直接拒绝畸形子路径。
func IsForwardableOpenAIResponsesRequestPath(c *gin.Context) bool {
	_, ok := sanitizedUpstreamPathSuffix(rawOpenAIResponsesRequestPathSuffix(c))
	return ok
}

// IsOpenAIResponsesInputTokensRequestPath reports whether the request targets
// the native Responses input-token counting endpoint.
func IsOpenAIResponsesInputTokensRequestPath(c *gin.Context) bool {
	return openAIResponsesRequestPathSuffix(c) == "/input_tokens"
}

// rawOpenAIResponsesRequestPathSuffix 仅做提取，不做任何安全判断。
func rawOpenAIResponsesRequestPathSuffix(c *gin.Context) string {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return ""
	}
	normalizedPath := strings.TrimRight(strings.TrimSpace(c.Request.URL.Path), "/")
	if normalizedPath == "" {
		return ""
	}
	idx := strings.LastIndex(normalizedPath, "/responses")
	if idx < 0 {
		return ""
	}
	suffix := normalizedPath[idx+len("/responses"):]
	if suffix == "" || suffix == "/" {
		return ""
	}
	if !strings.HasPrefix(suffix, "/") {
		return ""
	}
	return suffix
}

func appendOpenAIResponsesRequestPathSuffix(baseURL, suffix string) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	// 兜底：调用方漏了校验时，这里也不会把不合规的片段拼进上游 URL。
	trimmedSuffix, ok := sanitizedUpstreamPathSuffix(suffix)
	if !ok || trimmedBase == "" || trimmedSuffix == "" {
		return trimmedBase
	}
	return trimmedBase + trimmedSuffix
}

func (s *OpenAIGatewayService) replaceModelInResponseBody(body []byte, fromModel, toModel string) []byte {
	// 使用 gjson/sjson 精确替换 model 字段，避免全量 JSON 反序列化
	if m := gjson.GetBytes(body, "model"); m.Exists() && m.Str == fromModel {
		newBody, err := sjson.SetBytes(body, "model", toModel)
		if err != nil {
			return body
		}
		return newBody
	}
	return body
}

func getOpenAIReasoningEffortFromReqBody(reqBody map[string]any, requestedModel string) (value string, present bool) {
	if reqBody == nil {
		return "", false
	}
	if strings.TrimSpace(requestedModel) == "" {
		if m, ok := reqBody["model"].(string); ok {
			requestedModel = strings.TrimSpace(m)
		}
	}

	if effort := latestResponsesInputEffortFromMap(reqBody, recognizedResponsesEffort(requestedModel)); effort != "" {
		return normalizeOpenAIUsageReasoningEffort(effort, requestedModel), true
	}

	if openai.GPT63ModelID(requestedModel) != "" && hasExperimentalPersistentInMap(reqBody) {
		return ReasoningEffortPersistent, true
	}

	// Primary: reasoning.effort
	if reasoning, ok := reqBody["reasoning"].(map[string]any); ok {
		if effort, ok := reasoning["effort"].(string); ok && strings.TrimSpace(effort) != "" {
			return normalizeOpenAIUsageReasoningEffort(effort, requestedModel), true
		}
	}

	// Fallback: some clients may use a flat field.
	if effort, ok := reqBody["reasoning_effort"].(string); ok && strings.TrimSpace(effort) != "" {
		return normalizeOpenAIUsageReasoningEffort(effort, requestedModel), true
	}

	return "", false
}

func deriveOpenAIReasoningEffortFromModel(model string) string {
	if strings.TrimSpace(model) == "" {
		return ""
	}

	modelID := strings.TrimSpace(model)
	if strings.Contains(modelID, "/") {
		parts := strings.Split(modelID, "/")
		modelID = parts[len(parts)-1]
	}

	parts := strings.FieldsFunc(strings.ToLower(modelID), func(r rune) bool {
		switch r {
		case '-', '_', ' ':
			return true
		default:
			return false
		}
	})
	if len(parts) == 0 {
		return ""
	}

	return normalizeOpenAIReasoningEffortForModel(parts[len(parts)-1], modelID)
}

// deriveOpenAIReasoningEffortFromModelCandidates 依次对每个候选模型做后缀推导，
// 返回第一个非空结果。
func deriveOpenAIReasoningEffortFromModelCandidates(models []string) string {
	for _, model := range models {
		if value := deriveOpenAIReasoningEffortFromModel(model); value != "" {
			return value
		}
	}
	return ""
}

type openAIRequestView struct {
	body                      []byte
	Model                     string
	Stream                    bool
	PromptCacheKey            string
	PreviousResponseID        string
	ServiceTier               string
	ReasoningEffort           string
	ReasoningEffortTop        string
	HasExperimentalPersistent bool
	patches                   []openAIRequestPatch
	patchesDisabled           bool
}

type openAIRequestPatch struct {
	path   string
	delete bool
	value  any
}

func newOpenAIRequestView(body []byte) openAIRequestView {
	return newOpenAIRequestViewCtx(nil, body)
}

func newOpenAIRequestViewCtx(c *gin.Context, body []byte) openAIRequestView {
	if len(body) == 0 {
		return openAIRequestView{}
	}
	if top := RequestBodyTop(c, body); top.idx != nil {
		return openAIRequestView{
			body:                      body,
			Model:                     strings.Clone(strings.TrimSpace(top.Get("model").String())),
			Stream:                    top.Get("stream").Bool(),
			PromptCacheKey:            strings.Clone(strings.TrimSpace(top.Get("prompt_cache_key").String())),
			PreviousResponseID:        strings.Clone(strings.TrimSpace(top.Get("previous_response_id").String())),
			ServiceTier:               strings.Clone(strings.TrimSpace(top.Get("service_tier").String())),
			ReasoningEffort:           strings.Clone(strings.TrimSpace(top.Get("reasoning.effort").String())),
			ReasoningEffortTop:        strings.Clone(strings.TrimSpace(top.Get("reasoning_effort").String())),
			HasExperimentalPersistent: hasResponsesExperimentalPersistentTop(top, body),
		}
	}

	const (
		modelField uint8 = 1 << iota
		streamField
		promptCacheKeyField
		previousResponseIDField
		serviceTierField
		reasoningField
		reasoningEffortTopField
		allRequestViewFields = modelField | streamField | promptCacheKeyField |
			previousResponseIDField | serviceTierField | reasoningField | reasoningEffortTopField
	)

	view := openAIRequestView{body: body}
	var seen uint8
	// parseRawJSONView reads body without copying, so every string it returns is a window into body.
	// The view fields end up in OpenAIForwardResult, usage logs and billing commands, which sit in
	// queues for as long as the database is slow: clone them, or each queued record pins the whole
	// request body (megabytes) through a 20-byte model name.
	parseRawJSONView(body).ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "model":
			if seen&modelField == 0 {
				view.Model = strings.Clone(strings.TrimSpace(value.String()))
				seen |= modelField
			}
		case "stream":
			if seen&streamField == 0 {
				view.Stream = value.Bool()
				seen |= streamField
			}
		case "prompt_cache_key":
			if seen&promptCacheKeyField == 0 {
				view.PromptCacheKey = strings.Clone(strings.TrimSpace(value.String()))
				seen |= promptCacheKeyField
			}
		case "previous_response_id":
			if seen&previousResponseIDField == 0 {
				view.PreviousResponseID = strings.Clone(strings.TrimSpace(value.String()))
				seen |= previousResponseIDField
			}
		case "service_tier":
			if seen&serviceTierField == 0 {
				view.ServiceTier = strings.Clone(strings.TrimSpace(value.String()))
				seen |= serviceTierField
			}
		case "reasoning":
			if !view.HasExperimentalPersistent {
				if p := value.Get("experimental.persistent"); p.IsObject() || p.Type == gjson.True {
					view.HasExperimentalPersistent = true
				}
			}
			if seen&reasoningField == 0 {
				view.ReasoningEffort = strings.Clone(strings.TrimSpace(value.Get("effort").String()))
				seen |= reasoningField
			}
		case "reasoning_effort":
			if seen&reasoningEffortTopField == 0 {
				view.ReasoningEffortTop = strings.Clone(strings.TrimSpace(value.String()))
				seen |= reasoningEffortTopField
			}
		}
		return seen != allRequestViewFields
	})
	return view
}

// Decode 保留阶段一既有 full-map 行为；后续阶段会把调用点下沉到复杂分支。
func (v openAIRequestView) Decode(c *gin.Context) (map[string]any, error) {
	return getOpenAIRequestBodyMap(c, v.body)
}

func (v *openAIRequestView) MarkPatchSet(path string, value any) {
	if v == nil || v.patchesDisabled {
		return
	}
	path = strings.TrimSpace(path)
	if !isSimpleOpenAIRequestPatchPath(path) {
		v.DisablePatches()
		return
	}
	v.patches = append(v.patches, openAIRequestPatch{path: path, value: value})
}

func (v *openAIRequestView) MarkPatchDelete(path string) {
	if v == nil || v.patchesDisabled {
		return
	}
	path = strings.TrimSpace(path)
	if !isSimpleOpenAIRequestPatchPath(path) {
		v.DisablePatches()
		return
	}
	v.patches = append(v.patches, openAIRequestPatch{path: path, delete: true})
}

func isSimpleOpenAIRequestPatchPath(path string) bool {
	if path == "" || strings.ContainsRune(path, '\\') {
		return false
	}
	for _, part := range strings.Split(path, ".") {
		if strings.TrimSpace(part) == "" {
			return false
		}
	}
	return true
}

func (v *openAIRequestView) DisablePatches() {
	if v == nil {
		return
	}
	v.patchesDisabled = true
	v.patches = nil
}

func (v openAIRequestView) HasPatches() bool {
	return !v.patchesDisabled && len(v.patches) > 0
}

func (v openAIRequestView) ApplyPatches() ([]byte, error) {
	if v.patchesDisabled || len(v.patches) == 0 {
		return nil, errors.New("openai request patches disabled")
	}
	body := v.body
	for _, patch := range v.patches {
		var err error
		if patch.delete {
			body, err = sjson.DeleteBytes(body, patch.path)
		} else {
			body, err = sjson.SetBytes(body, patch.path, patch.value)
		}
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}

func setOpenAIRequestMapPath(reqBody map[string]any, path string, value any) {
	path = strings.TrimSpace(path)
	if reqBody == nil || path == "" {
		return
	}
	parts := strings.Split(path, ".")
	current := reqBody
	for _, part := range parts[:len(parts)-1] {
		part = strings.TrimSpace(part)
		if part == "" {
			return
		}
		next, _ := current[part].(map[string]any)
		if next == nil {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	if last != "" {
		current[last] = value
	}
}

func deleteOpenAIRequestMapPath(reqBody map[string]any, path string) {
	path = strings.TrimSpace(path)
	if reqBody == nil || path == "" {
		return
	}
	parts := strings.Split(path, ".")
	current := reqBody
	for _, part := range parts[:len(parts)-1] {
		part = strings.TrimSpace(part)
		if part == "" {
			return
		}
		next, _ := current[part].(map[string]any)
		if next == nil {
			return
		}
		current = next
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	if last != "" {
		delete(current, last)
	}
}

func extractOpenAIRequestMetaFromBody(body []byte) (model string, stream bool, promptCacheKey string) {
	view := newOpenAIRequestView(body)
	return view.Model, view.Stream, view.PromptCacheKey
}

func normalizeOpenAIOAuthResponsesCompatibilityFields(reqBody map[string]any) bool {
	if reqBody == nil {
		return false
	}
	changed := false
	if prompt, exists := reqBody["prompt"]; exists {
		if input, hasInput := reqBody["input"]; !hasInput || input == nil {
			if prompt != nil {
				reqBody["input"] = prompt
			}
		}
		delete(reqBody, "prompt")
		changed = true
	}
	if _, exists := reqBody["commands"]; exists {
		delete(reqBody, "commands")
		changed = true
	}
	// Codex can attach internal message metadata when a custom provider is
	// named OpenAI. ChatGPT rejects this field on input items (#7066).
	input, _ := reqBody["input"].([]any)
	for _, value := range input {
		item, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if _, exists := item["internal_chat_message_metadata_passthrough"]; exists {
			delete(item, "internal_chat_message_metadata_passthrough")
			changed = true
		}
		if isResponsesCompactionItemType(stringValue(item["type"])) {
			if _, exists := item["metadata"]; exists {
				delete(item, "metadata")
				changed = true
			}
		}
	}
	return changed
}

func resolveOrLocalBodyTop(c *gin.Context, body []byte) BodyTop {
	top := RequestBodyTop(c, body)
	if top.idx == nil && int64(len(body)) >= bodyTopMinBytes.Load() {
		top = BodyTop{body: body, idx: &bodyTopIndex{body: body}}
	}
	return top
}

func normalizeOpenAIOAuthResponsesCompatibilityBody(body []byte) ([]byte, bool, error) {
	return normalizeOpenAIOAuthResponsesCompatibilityBodyTop(body, resolveOrLocalBodyTop(nil, body))
}

func normalizeOpenAIOAuthResponsesCompatibilityBodyTop(body []byte, top BodyTop) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	normalized := body
	changed := false
	prompt := top.Get("prompt")
	if prompt.Exists() {
		input := top.Get("input")
		if prompt.Type != gjson.Null && (!input.Exists() || input.Type == gjson.Null) {
			next, err := sjson.SetRawBytes(normalized, "input", []byte(prompt.Raw))
			if err != nil {
				return body, false, fmt.Errorf("normalize oauth responses prompt: %w", err)
			}
			normalized = next
		}
		next, err := sjson.DeleteBytes(normalized, "prompt")
		if err != nil {
			return body, false, fmt.Errorf("normalize oauth responses delete prompt: %w", err)
		}
		normalized = next
		changed = true
		top = resolveOrLocalBodyTop(nil, normalized)
	}
	if top.Get("commands").Exists() {
		next, err := sjson.DeleteBytes(normalized, "commands")
		if err != nil {
			return body, false, fmt.Errorf("normalize oauth responses delete commands: %w", err)
		}
		normalized = next
		changed = true
		top = resolveOrLocalBodyTop(nil, normalized)
	}
	// Only remove the input-item field, never same-named user content.
	hasPassthroughMeta := bytes.Contains(normalized, []byte("internal_chat_message_metadata_passthrough"))
	hasCompactionMeta := bytes.Contains(normalized, openAICompactionNeedle) && bytes.Contains(normalized, openAIMetadataNeedle)
	if !hasPassthroughMeta && !hasCompactionMeta && !bytes.Contains(normalized, []byte(`\u`)) {
		return normalized, changed, nil
	}
	input := top.Get("input")
	if !input.IsArray() {
		return normalized, changed, nil
	}
	rewritten, inputChanged, rewriteErr := rewriteJSONArrayItemsSinglePass(normalized, input, func(item gjson.Result) ([]byte, bool, error) {
		if !item.IsObject() {
			return nil, false, nil
		}
		if isResponsesCompactionItemType(item.Get("type").String()) {
			return sanitizeJSONItemFields(item, openAICompactionDropFields[:]...)
		}
		return sanitizeJSONItemFields(item, "internal_chat_message_metadata_passthrough")
	})
	if rewriteErr != nil {
		return body, false, fmt.Errorf("normalize oauth input metadata: %w", rewriteErr)
	}
	if inputChanged {
		normalized = rewritten
		changed = true
	}
	return normalized, changed, nil
}

func normalizeGPT63ResponsesRequest(body []byte, model string) ([]byte, error) {
	if openai.GPT63ModelID(model) == "" {
		return body, nil
	}
	if err := validateGPT61RawEffort(body, model); err != nil {
		return body, err
	}
	normalized, _, err := normalizeGPT6ResponsesSampling(body, model)
	return normalized, err
}

func normalizeGPT6ResponsesSampling(body []byte, model string) ([]byte, bool, error) {
	return normalizeGPT6ResponsesSamplingTop(body, model, resolveOrLocalBodyTop(nil, body))
}

func normalizeGPT6ResponsesSamplingTop(body []byte, model string, top BodyTop) ([]byte, bool, error) {
	if (!openai.IsGPT6SolOrLunaModelSpelling(model) && !openai.IsGPT61SolModelSpelling(model) && !openai.IsGPT61TerraModelSpelling(model) && openai.GPT62ModelID(model) == "" && openai.GPT63ModelID(model) == "") || top.Get("reasoning.effort").String() == "none" {
		return body, false, nil
	}
	out := body
	changed := false
	for _, key := range []string{"temperature", "top_p", "top_logprobs", "logprobs"} {
		if !top.Get(key).Exists() {
			continue
		}
		var err error
		out, err = sjson.DeleteBytes(out, key)
		if err != nil {
			return body, false, fmt.Errorf("remove GPT-6 sampling parameter %s: %w", key, err)
		}
		changed = true
		top = resolveOrLocalBodyTop(nil, out)
	}
	if include := top.Get("include"); include.IsArray() {
		items := include.Array()
		for i := len(items) - 1; i >= 0; i-- {
			if items[i].String() != "message.output_text.logprobs" {
				continue
			}
			var err error
			out, err = sjson.DeleteBytes(out, fmt.Sprintf("include.%d", i))
			if err != nil {
				return body, false, fmt.Errorf("remove GPT-6 logprobs include: %w", err)
			}
			changed = true
		}
	}
	return out, changed, nil
}

func normalizeOpenAIResponsesReasoningMode(body []byte, model string) ([]byte, bool, error) {
	return normalizeOpenAIResponsesReasoningModeTop(body, model, resolveOrLocalBodyTop(nil, body))
}

func normalizeOpenAIResponsesReasoningModeTop(body []byte, model string, top BodyTop) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	// GPT-6 家族的 reasoning.mode 与 reasoning.effort 是独立参数，不做兼容替换，
	// 但开启思考时上游不接受采样参数，这里去掉。优先用映射后的出站模型：
	// 请求体里的 model 可能是分组对外别名；没传映射时回退到请求体里的模型。
	bodyModel := ""
	bodyModelLoaded := false
	loadBodyModel := func() string {
		if !bodyModelLoaded {
			bodyModel = top.Get("model").String()
			bodyModelLoaded = true
		}
		return bodyModel
	}
	target := model
	if strings.TrimSpace(target) == "" {
		target = loadBodyModel()
	}
	if openai.IsGPT6SolOrLunaModelSpelling(target) || openai.IsGPT61SolModelSpelling(target) || openai.IsGPT61TerraModelSpelling(target) || openai.GPT62ModelID(target) != "" || openai.GPT63ModelID(target) != "" {
		return normalizeGPT6ResponsesSamplingTop(body, target, top)
	}
	// Astra 走请求体里的模型名判断，mode 原样保留。
	if isOpenAIGPT6AstraModel(loadBodyModel()) {
		return body, false, nil
	}
	mode := top.Get("reasoning.mode")
	if !mode.Exists() || mode.Type != gjson.String {
		return body, false, nil
	}
	updated := body
	effort := top.Get("reasoning.effort")
	if (!effort.Exists() || effort.Type == gjson.Null || strings.TrimSpace(effort.String()) == "") &&
		strings.EqualFold(strings.TrimSpace(mode.String()), "pro") {
		var err error
		updated, err = sjson.SetBytes(updated, "reasoning.effort", "max")
		if err != nil {
			return body, false, fmt.Errorf("set reasoning effort for mode=pro: %w", err)
		}
	}
	updated, err := sjson.DeleteBytes(updated, "reasoning.mode")
	if err != nil {
		return body, false, fmt.Errorf("delete unsupported reasoning.mode: %w", err)
	}
	if reasoning := gjson.GetBytes(updated, "reasoning"); reasoning.Exists() && reasoning.IsObject() && len(reasoning.Map()) == 0 {
		updated, err = sjson.DeleteBytes(updated, "reasoning")
		if err != nil {
			return body, false, fmt.Errorf("delete empty reasoning object: %w", err)
		}
	}
	return updated, true, nil
}

func normalizeOpenAIResponseFormatSchemasBody(body []byte) ([]byte, bool, error) {
	return normalizeOpenAIResponseFormatSchemasBodyTop(body, resolveOrLocalBodyTop(nil, body))
}

func normalizeOpenAIResponseFormatSchemasBodyTop(body []byte, top BodyTop) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	// Fast-skip when "json_schema" does not appear anywhere (guarded against \u escapes).
	if !bytes.Contains(body, []byte("json_schema")) && !bytes.Contains(body, []byte(`\u`)) {
		return body, false, nil
	}
	textFormat := strings.TrimSpace(top.Get("text.format.type").String())
	responseFormat := strings.TrimSpace(top.Get("response_format.type").String())
	if textFormat != "json_schema" && responseFormat != "json_schema" {
		return body, false, nil
	}
	var reqBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &reqBody); err != nil {
		return body, false, fmt.Errorf("normalize responses schema body: %w", err)
	}
	if !normalizeOpenAIResponseFormatSchemas(reqBody) {
		return body, false, nil
	}
	normalized, err := json.Marshal(reqBody)
	if err != nil {
		return body, false, fmt.Errorf("serialize normalized responses schema body: %w", err)
	}
	return normalized, true, nil
}

func stripOpenAIChatGPTInternalUnsupportedFields(body []byte, top BodyTop, errPrefix string) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}
	var present [8]bool
	anyPresent := false
	if top.idx != nil {
		for i, field := range openAIChatGPTInternalUnsupportedFields {
			if top.Get(field).Exists() {
				present[i] = true
				anyPresent = true
			}
		}
	} else {
		// Single-pass top-level scan for small/unindexed bodies; fall back to gjson on
		// escaped keys or malformed JSON.
		walked := jsonForEachMember(jsonView(body), func(key, _ string) bool {
			for i, field := range openAIChatGPTInternalUnsupportedFields {
				if key == field {
					present[i] = true
					anyPresent = true
					break
				}
			}
			return true
		})
		if !walked {
			for i, field := range openAIChatGPTInternalUnsupportedFields {
				if gjson.Get(jsonView(body), field).Exists() {
					present[i] = true
					anyPresent = true
				}
			}
		}
	}
	if !anyPresent {
		return body, false, nil
	}
	normalized := body
	changed := false
	for i, field := range openAIChatGPTInternalUnsupportedFields {
		if !present[i] {
			continue
		}
		next, deleteErr := sjson.DeleteBytes(normalized, field)
		if deleteErr != nil {
			return body, false, fmt.Errorf("%s %s: %w", errPrefix, field, deleteErr)
		}
		normalized = next
		changed = true
	}
	return normalized, changed, nil
}

// openAIResponsesInputMayHaveOrphanToolOutputs is a one-sided, zero-decode probe
// guarding decodeOpenAIJSONUseNumber + sanitizeOpenAIResponsesOrphanToolOutputs.
// It returns false ONLY when guaranteed that sanitizeOpenAIResponsesOrphanToolOutputs
// would return false; on any escape, non-ASCII tracked field, duplicate tracked key,
// malformed JSON, or confirmed orphan it returns true to defer to the real decoder.
func openAIResponsesInputMayHaveOrphanToolOutputs(body []byte, inputRaw string, hasPreviousResponseID bool) bool {
	if !bytes.Contains(body, []byte(`\u`)) &&
		!bytes.Contains(body, []byte("function_call_output")) &&
		!bytes.Contains(body, []byte("tool_search_output")) &&
		!bytes.Contains(body, []byte("custom_tool_call_output")) &&
		!bytes.Contains(body, []byte("mcp_tool_call_output")) {
		return false
	}
	if hasPreviousResponseID && !bytes.Contains(body, []byte(`\u`)) &&
		bytes.Count(body, []byte(`"previous_response_id"`)) == 1 {
		return false
	}

	var callIDs map[string]struct{}
	var refIDs map[string]struct{}
	var candidateBuf [16]string
	candidateCallIDs := candidateBuf[:0]
	needsFullDecode := false

	ok := jsonForEachElement(inputRaw, func(elem string) bool {
		i := jsonSkipSpace(elem, 0)
		if i >= len(elem) || elem[i] != '{' {
			return true
		}
		var itemType, callID, id, name string
		var seenType, seenCallID, seenID, seenName bool
		memberOK := jsonForEachMember(elem, func(key, val string) bool {
			switch key {
			case "type":
				if seenType {
					needsFullDecode = true
					return false
				}
				seenType = true
				s, plain := jsonPlainString(val)
				if !plain {
					needsFullDecode = true
					return false
				}
				itemType = s
			case "call_id":
				if seenCallID {
					needsFullDecode = true
					return false
				}
				seenCallID = true
				s, plain := jsonPlainString(val)
				if !plain {
					needsFullDecode = true
					return false
				}
				callID = s
			case "id":
				if seenID {
					needsFullDecode = true
					return false
				}
				seenID = true
				s, plain := jsonPlainString(val)
				if !plain {
					needsFullDecode = true
					return false
				}
				id = s
			case "name":
				if seenName {
					needsFullDecode = true
					return false
				}
				seenName = true
				s, plain := jsonPlainString(val)
				if !plain {
					needsFullDecode = true
					return false
				}
				name = s
			}
			return true
		})
		if !memberOK || needsFullDecode {
			needsFullDecode = true
			return false
		}
		trimmedType := strings.TrimSpace(itemType)
		if trimmedType == "item_reference" {
			if tid := strings.TrimSpace(id); tid != "" {
				if refIDs == nil {
					refIDs = make(map[string]struct{}, 8)
				}
				refIDs[tid] = struct{}{}
			}
			return true
		}
		if isCodexToolCallContextItemType(trimmedType) && !isCodexVideoCallItemType(trimmedType) {
			cid := strings.TrimSpace(callID)
			if cid == "" {
				cid = strings.TrimSpace(id)
			}
			if cid != "" {
				if callIDs == nil {
					callIDs = make(map[string]struct{}, 8)
				}
				callIDs[cid] = struct{}{}
			}
		}
		if openAIResponsesOrphanCleanupCandidate(trimmedType) {
			cid := strings.TrimSpace(callID)
			if cid == "" && trimmedType == "function_call_output" && strings.TrimSpace(name) != "" {
				return true
			}
			if cid == "" {
				needsFullDecode = true
				return false
			}
			candidateCallIDs = append(candidateCallIDs, cid)
		}
		return true
	})
	if !ok || needsFullDecode {
		return true
	}
	for _, cid := range candidateCallIDs {
		_, hasCall := callIDs[cid]
		_, hasRef := refIDs[cid]
		if !hasCall && !hasRef {
			return true
		}
	}
	return false
}

func normalizeOpenAIResponsesWebSocketCompatibilityBody(body []byte, account *Account, responsesLite bool) ([]byte, bool, error) {
	return normalizeOpenAIResponsesCompatibilityBodyWithContext(nil, body, account, responsesLite, false, false)
}

func normalizeOpenAIResponsesCompatibilityBody(body []byte, account *Account, responsesLite bool, compact bool) ([]byte, bool, error) {
	return normalizeOpenAIResponsesCompatibilityBodyWithContext(nil, body, account, responsesLite, compact, false)
}

func normalizeOpenAIResponsesCompatibilityBodyWithContext(
	c *gin.Context,
	body []byte,
	account *Account,
	responsesLite bool,
	compact bool,
	alreadyOAuthNormalized bool,
) ([]byte, bool, error) {
	if account == nil || !account.IsOpenAI() {
		return body, false, nil
	}
	normalized := body
	changed := false
	legacyChanged := false
	if account.IsOpenAIOAuthLike() {
		var err error
		normalized, legacyChanged, err = normalizeOpenAIResponsesLegacyIngress(c, body)
		if err != nil {
			return body, false, err
		}
		changed = legacyChanged
	}
	if accountResolvesToOfficialOpenAIEndpoint(account) {
		if next, normalizedReasoningContent, err := normalizeOpenAIResponsesReasoningContentReplay(normalized); err != nil {
			return body, false, err
		} else if normalizedReasoningContent {
			normalized = next
			changed = true
		}
	}
	if account.IsOpenAIApiKey() {
		if next, normalizedParallel, err := normalizeOpenAIParallelToolCallsWithoutTools(c, normalized, responsesLite); err != nil {
			return body, false, err
		} else if normalizedParallel {
			normalized = next
			changed = true
		}
		if next, normalizedReasoning, err := normalizeOpenAIAPIKeyStoreFalseReasoningReplay(c, normalized, false); err != nil {
			return body, false, err
		} else if normalizedReasoning {
			normalized = next
			changed = true
		}
	}
	if sanitized, idsChanged, err := sanitizeOpenAIResponsesInputItemIDsCtx(c, normalized); err != nil {
		return body, false, fmt.Errorf("sanitize websocket Responses input item IDs: %w", err)
	} else if idsChanged {
		normalized = sanitized
		changed = true
	}
	if compactionSanitized, compactionChanged, err := sanitizeOpenAICompactionInputMetadataBodyCtx(c, normalized); err != nil {
		return body, false, fmt.Errorf("sanitize Responses compaction input metadata: %w", err)
	} else if compactionChanged {
		normalized = compactionSanitized
		changed = true
	}
	if audioNormalized, audioChanged, err := normalizeOpenAIResponsesInputAudioParts(normalized); err != nil {
		return body, false, fmt.Errorf("normalize Responses input_audio parts: %w", err)
	} else if audioChanged {
		normalized = audioNormalized
		changed = true
	}

	top := resolveOrLocalBodyTop(c, normalized)
	skipDuplicateOAuthPasses := alreadyOAuthNormalized && !legacyChanged
	if !skipDuplicateOAuthPasses {
		if account.IsOpenAI() && account.IsOAuth() {
			reasoningModel := top.Get("model").String()
			if !account.IsOpenAIPassthroughModelFilterEnabled() {
				reasoningModel = account.GetMappedModel(reasoningModel)
			}
			if reasoningBody, reasoningChanged, err := normalizeOpenAIResponsesReasoningModeTop(normalized, reasoningModel, top); err != nil {
				return body, false, err
			} else if reasoningChanged {
				normalized = reasoningBody
				changed = true
				top = resolveOrLocalBodyTop(c, normalized)
			}
		}
		if account.IsOpenAIOAuthLike() {
			oauthBody, oauthChanged, err := normalizeOpenAIOAuthResponsesCompatibilityBodyTop(normalized, top)
			if err != nil {
				return body, false, err
			}
			if oauthChanged {
				normalized = oauthBody
				changed = true
				top = resolveOrLocalBodyTop(c, normalized)
			}
			strippedBody, strippedChanged, stripErr := stripOpenAIChatGPTInternalUnsupportedFields(normalized, top, "normalize websocket body delete")
			if stripErr != nil {
				return body, false, stripErr
			}
			if strippedChanged {
				normalized = strippedBody
				changed = true
				top = resolveOrLocalBodyTop(c, normalized)
			}
		}
	}
	needsOrphanCleanup := false
	if account.IsOpenAIOAuthLike() {
		if inputRes := top.Get("input"); inputRes.IsArray() {
			prevRes := top.Get("previous_response_id")
			hasPrevRespID := prevRes.Type == gjson.String && strings.TrimSpace(prevRes.Str) != ""
			needsOrphanCleanup = openAIResponsesInputMayHaveOrphanToolOutputs(normalized, inputRes.Raw, hasPrevRespID)
		}
	}
	if needsOrphanCleanup || openAIResponsesInputMayNeedTruncation(normalized) {
		var reqBody map[string]any
		if err := decodeOpenAIJSONUseNumber(normalized, &reqBody); err != nil {
			return body, false, fmt.Errorf("normalize websocket Responses body: %w", err)
		}
		mapChanged := false
		if needsOrphanCleanup {
			if input, ok := reqBody["input"].([]any); ok && sanitizeOpenAIResponsesOrphanToolOutputs(
				reqBody,
				input,
				strings.TrimSpace(firstNonEmptyString(reqBody["previous_response_id"])) != "",
			) {
				mapChanged = true
			}
		}
		if truncateOpenAIResponsesInputText(reqBody) {
			mapChanged = true
		}
		if mapChanged {
			next, err := marshalOpenAIUpstreamJSON(reqBody)
			if err != nil {
				return body, false, fmt.Errorf("serialize normalized websocket Responses body: %w", err)
			}
			normalized = next
			changed = true
			top = resolveOrLocalBodyTop(c, normalized)
		}
	}
	if !skipDuplicateOAuthPasses {
		if schemaBody, schemaChanged, err := normalizeOpenAIResponseFormatSchemasBodyTop(normalized, top); err != nil {
			return body, false, err
		} else if schemaChanged {
			normalized = schemaBody
			changed = true
		}
	}
	if openAIRequestBodyImageGenerationToolNeedsNormalization(c, normalized) {
		var reqBody map[string]any
		if err := json.Unmarshal(normalized, &reqBody); err != nil {
			return body, false, fmt.Errorf("normalize websocket image tool body: %w", err)
		}
		if normalizeOpenAIResponsesImageGenerationTools(reqBody) {
			next, err := json.Marshal(reqBody)
			if err != nil {
				return body, false, fmt.Errorf("serialize normalized websocket image tool body: %w", err)
			}
			normalized = next
			changed = true
		}
	}
	if schemaBody, schemaChanged, err := sanitizeOpenAIResponsesToolSchemasForPlatform(normalized, account.Platform); err != nil {
		return body, false, fmt.Errorf("normalize websocket tool schemas: %w", err)
	} else if schemaChanged {
		normalized = schemaBody
		changed = true
	}
	if aliasBody, aliasChanged, aliasErr := normalizeOpenAIResponsesLegacyWebSearchToolTypeCtx(c, normalized); aliasErr != nil {
		return body, false, fmt.Errorf("normalize websocket legacy web search tool: %w", aliasErr)
	} else if aliasChanged {
		normalized = aliasBody
		changed = true
	}
	if account.IsOpenAIOAuthLike() && !compact {
		webSearchBody, webSearchChanged, webSearchErr := ensureOpenAIOAuthWebSearchToolForHistoryBody(normalized, responsesLite)
		if webSearchErr != nil {
			return body, false, fmt.Errorf("normalize websocket body: %w", webSearchErr)
		}
		normalized = webSearchBody
		changed = changed || webSearchChanged
	}
	// Keep this last: earlier compatibility passes may filter or rebuild input.
	// Remote compaction v2 requires one trigger as the final input item.
	if triggerBody, triggerChanged, err := NormalizeCompactionTriggerInputOrderCtx(c, normalized); err != nil {
		return body, false, fmt.Errorf("normalize websocket compaction trigger order: %w", err)
	} else if triggerChanged {
		normalized = triggerBody
		changed = true
	}
	return normalized, changed, nil
}

// normalizeOpenAIPassthroughOAuthBody 将透传 OAuth 请求体收敛为旧链路关键行为：
// 1) 删除 ChatGPT internal API 不支持的顶层 Responses 参数
// 2) store=false 3) 非 compact 保持 stream=true；compact 强制 stream=false
func normalizeOpenAIPassthroughOAuthBody(body []byte, compact bool) ([]byte, bool, error) {
	return normalizeOpenAIPassthroughOAuthBodyWithContext(nil, body, "", compact)
}

func normalizeOpenAIPassthroughOAuthBodyWithContext(c *gin.Context, body []byte, model string, compact bool) ([]byte, bool, error) {
	if len(body) == 0 {
		return body, false, nil
	}

	top := resolveOrLocalBodyTop(c, body)
	normalized, changed, err := normalizeOpenAIOAuthResponsesCompatibilityBodyTop(body, top)
	if err != nil {
		return body, false, err
	}
	if changed {
		top = resolveOrLocalBodyTop(c, normalized)
	}
	if reasoningBody, reasoningChanged, reasoningErr := normalizeOpenAIResponsesReasoningModeTop(normalized, model, top); reasoningErr != nil {
		return body, false, reasoningErr
	} else if reasoningChanged {
		normalized = reasoningBody
		changed = true
		top = resolveOrLocalBodyTop(c, normalized)
	}

	if strippedBody, strippedChanged, stripErr := stripOpenAIChatGPTInternalUnsupportedFields(normalized, top, "normalize passthrough body delete"); stripErr != nil {
		return body, false, stripErr
	} else if strippedChanged {
		normalized = strippedBody
		changed = true
		top = resolveOrLocalBodyTop(c, normalized)
	}
	if schemaBody, schemaChanged, schemaErr := normalizeOpenAIResponseFormatSchemasBodyTop(normalized, top); schemaErr != nil {
		return body, false, schemaErr
	} else if schemaChanged {
		normalized = schemaBody
		changed = true
		top = resolveOrLocalBodyTop(c, normalized)
	}

	if inputResult := top.Get("input"); inputResult.Exists() {
		switch {
		case inputResult.Type == gjson.String:
			text := inputResult.String()
			var inputValue any
			if strings.TrimSpace(text) != "" {
				inputValue = []any{map[string]any{
					"type": "message", "role": "user", "content": text,
				}}
			} else {
				inputValue = []any{}
			}
			next, err := sjson.SetBytes(normalized, "input", inputValue)
			if err != nil {
				return body, false, fmt.Errorf("normalize passthrough body input string: %w", err)
			}
			normalized = next
			changed = true
			top = resolveOrLocalBodyTop(c, normalized)
		case inputResult.Type == gjson.JSON && !inputResult.IsArray():
			next, err := sjson.SetRawBytes(normalized, "input", []byte("["+inputResult.Raw+"]"))
			if err != nil {
				return body, false, fmt.Errorf("normalize passthrough body input object: %w", err)
			}
			normalized = next
			changed = true
			top = resolveOrLocalBodyTop(c, normalized)
		}
	}

	if compact {
		if store := top.Get("store"); store.Exists() {
			next, err := sjson.DeleteBytes(normalized, "store")
			if err != nil {
				return body, false, fmt.Errorf("normalize passthrough body delete store: %w", err)
			}
			normalized = next
			changed = true
			top = resolveOrLocalBodyTop(c, normalized)
		}
		if stream := top.Get("stream"); stream.Exists() {
			next, err := sjson.DeleteBytes(normalized, "stream")
			if err != nil {
				return body, false, fmt.Errorf("normalize passthrough body delete stream: %w", err)
			}
			normalized = next
			changed = true
		}
	} else {
		if store := top.Get("store"); !store.Exists() || store.Type != gjson.False {
			next, err := sjson.SetBytes(normalized, "store", false)
			if err != nil {
				return body, false, fmt.Errorf("normalize passthrough body store=false: %w", err)
			}
			normalized = next
			changed = true
			top = resolveOrLocalBodyTop(c, normalized)
		}
		if stream := top.Get("stream"); !stream.Exists() || stream.Type != gjson.True {
			next, err := sjson.SetBytes(normalized, "stream", true)
			if err != nil {
				return body, false, fmt.Errorf("normalize passthrough body stream=true: %w", err)
			}
			normalized = next
			changed = true
		}
	}

	return normalized, changed, nil
}

func detectOpenAIPassthroughInstructionsRejectReason(reqModel string, body []byte) string {
	if !isOpenAICodexModel(reqModel) {
		return ""
	}

	instructions := gjson.Get(jsonView(body), "instructions")
	if !instructions.Exists() {
		return ""
	}
	if instructions.Type != gjson.String {
		return "instructions_not_string"
	}
	if strings.TrimSpace(instructions.String()) == "" {
		return "instructions_empty"
	}
	return ""
}

func isOpenAICodexModel(model string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(model)), "codex")
}

// extractOpenAIReasoningEffortFromBody 按优先级传入模型候选（如 upstreamModel,
// billingModel, originalModel）：显式 effort 的模型归一化（max 保留判定）用第一个
// 非空候选；body 未携带 effort 时的模型后缀推导依次尝试每个候选——OAuth 的
// normalizeCodexModel 会剥掉 upstreamModel 的 effort 后缀，只有原始模型名还留着。
func isGPT63ModelCandidate(modelCandidates []string, top BodyTop) bool {
	for _, candidate := range modelCandidates {
		if openai.GPT63ModelID(candidate) != "" {
			return true
		}
	}
	return openai.GPT63ModelID(top.Get("model").String()) != ""
}

func extractOpenAIReasoningEffortFromView(view openAIRequestView, modelCandidates ...string) *string {
	model := firstNonEmpty(modelCandidates...)
	if model == "" {
		model = view.Model
	}
	if _, inputEffort := latestResponsesInputEffort(nil, view.body, recognizedResponsesEffort(model)); inputEffort != "" {
		normalized := normalizeOpenAIUsageReasoningEffort(inputEffort, model)
		if normalized == "" {
			return nil
		}
		return &normalized
	}
	if openai.GPT63ModelID(model) != "" && view.HasExperimentalPersistent {
		value := ReasoningEffortPersistent
		return &value
	}
	reasoningEffort := view.ReasoningEffort
	if reasoningEffort == "" {
		reasoningEffort = view.ReasoningEffortTop
	}
	if reasoningEffort != "" {
		normalized := normalizeOpenAIUsageReasoningEffort(reasoningEffort, model)
		if normalized == "" {
			return nil
		}
		return &normalized
	}
	value := deriveOpenAIReasoningEffortFromModelCandidates(modelCandidates)
	if value == "" {
		return nil
	}
	return &value
}

func extractOpenAIReasoningEffortFromBody(c *gin.Context, body []byte, modelCandidates ...string) *string {
	top := RequestBodyTop(c, body)
	model := firstNonEmpty(modelCandidates...)
	if model == "" {
		model = strings.TrimSpace(top.Get("model").String())
	}
	if _, inputEffort := latestResponsesInputEffort(c, body, recognizedResponsesEffort(model)); inputEffort != "" {
		normalized := normalizeOpenAIUsageReasoningEffort(inputEffort, model)
		if normalized == "" {
			return nil
		}
		return &normalized
	}
	if openai.GPT63ModelID(model) != "" && hasResponsesExperimentalPersistentTop(top, body) {
		value := ReasoningEffortPersistent
		return &value
	}
	reasoningEffort := strings.TrimSpace(top.Get("reasoning.effort").String())
	if reasoningEffort == "" {
		reasoningEffort = strings.TrimSpace(top.Get("reasoning_effort").String())
	}
	if reasoningEffort != "" {
		normalized := normalizeOpenAIUsageReasoningEffort(reasoningEffort, model)
		if normalized == "" {
			return nil
		}
		return &normalized
	}

	value := deriveOpenAIReasoningEffortFromModelCandidates(modelCandidates)
	if value == "" {
		return nil
	}
	return &value
}

const responsesConfigurationUpdate = "configuration_update"

// JSONMayEscapePlainASCII reports whether raw JSON bytes contain a \u escape
// that could spell a plain ASCII key or string value without matching literal
// byte substrings.
func JSONMayEscapePlainASCII(body []byte) bool {
	return bytes.Contains(body, []byte(`\u`))
}

func bodyMayContainConfigurationUpdate(body []byte) bool {
	return bytes.Contains(body, []byte(responsesConfigurationUpdate)) || HasJSONIdentifierUnicodeEscape(body)
}

func isGPT63PersistentEffort(model, effort string) bool {
	return openai.GPT63ModelID(model) != "" && strings.EqualFold(strings.TrimSpace(effort), "disabled")
}

// recognizedResponsesEffort selects efforts that both policy enforcement and
// forwarded usage tracking recognize. A trailing unknown configuration_update
// cannot shadow an earlier recognized effort, while requested usage keeps the
// raw client choice.
func recognizedResponsesEffort(model string) func(string) bool {
	return func(effort string) bool {
		if _, ok := isRecognizedReasoningEffortEnum(effort); ok {
			return true
		}
		return isGPT63PersistentEffort(model, effort)
	}
}

// latestResponsesInputEffort returns the index and effort of the last
// input[].type=="configuration_update" entry whose reasoning.effort satisfies
// accept (or any non-empty effort when accept is nil).
//
// Responses clients can pin top-level reasoning.effort for prompt caching while
// appending per-turn configuration_update items to input[]. Returning the index
// lets policy rewrite only the active update without mutating cached prefixes.
func latestResponsesInputEffort(c *gin.Context, body []byte, accept func(string) bool) (int, string) {
	if !bodyMayContainConfigurationUpdate(body) {
		return -1, ""
	}
	input := RequestBodyTop(c, body).Get("input")
	if !input.IsArray() {
		return -1, ""
	}
	idx, lastIdx := 0, -1
	var latest string
	input.ForEach(func(_, item gjson.Result) bool {
		if typ := item.Get("type"); typ.Type == gjson.String && typ.Str == responsesConfigurationUpdate {
			if field := item.Get("reasoning.effort"); field.Type == gjson.String {
				if effort := strings.TrimSpace(field.Str); effort != "" && (accept == nil || accept(effort)) {
					lastIdx, latest = idx, effort
				}
			}
		}
		idx++
		return true
	})
	return lastIdx, latest
}

func latestResponsesInputEffortFromMap(reqBody map[string]any, accept func(string) bool) string {
	items, _ := reqBody["input"].([]any)
	for i := len(items) - 1; i >= 0; i-- {
		item, _ := items[i].(map[string]any)
		if item["type"] != responsesConfigurationUpdate {
			continue
		}
		reasoning, _ := item["reasoning"].(map[string]any)
		raw, _ := reasoning["effort"].(string)
		if effort := strings.TrimSpace(raw); effort != "" && (accept == nil || accept(effort)) {
			return effort
		}
	}
	return ""
}

func hasResponsesExperimentalPersistent(body []byte) bool {
	return hasResponsesExperimentalPersistentTop(RequestBodyTop(nil, body), body)
}

func hasResponsesExperimentalPersistentTop(top BodyTop, body []byte) bool {
	if len(body) == 0 {
		return false
	}
	if top.idx == nil && !bytes.Contains(body, []byte("persistent")) && !JSONMayEscapePlainASCII(body) {
		return false
	}
	p := top.Get("reasoning.experimental.persistent")
	return p.IsObject() || p.Type == gjson.True
}

func hasExperimentalPersistentInMap(reqBody map[string]any) bool {
	reasoning, _ := reqBody["reasoning"].(map[string]any)
	experimental, _ := reasoning["experimental"].(map[string]any)
	if persistent, ok := experimental["persistent"].(map[string]any); ok && persistent != nil {
		return true
	}
	if enabled, ok := experimental["persistent"].(bool); ok && enabled {
		return true
	}
	return false
}

type requestedReasoningEffortScan struct {
	bodyModel                 string
	inputEffort               string
	topOpenAIEffort           string
	outputConfigEffort        string
	hasExperimentalPersistent bool
}

func scanRequestedReasoningEffortFields(c *gin.Context, body []byte) requestedReasoningEffortScan {
	var scan requestedReasoningEffortScan
	if len(body) == 0 {
		return scan
	}
	_, scan.inputEffort = latestResponsesInputEffort(c, body, nil)
	top := RequestBodyTop(c, body)
	if top.idx != nil {
		scan.bodyModel = strings.Clone(strings.TrimSpace(top.Get("model").String()))
		scan.hasExperimentalPersistent = hasResponsesExperimentalPersistentTop(top, body)
		if effort := strings.TrimSpace(top.Get("reasoning.effort").String()); effort != "" {
			scan.topOpenAIEffort = strings.Clone(effort)
		} else if effort := strings.TrimSpace(top.Get("reasoning_effort").String()); effort != "" {
			scan.topOpenAIEffort = strings.Clone(effort)
		}
		if effort := strings.TrimSpace(top.Get("output_config.effort").String()); effort != "" {
			scan.outputConfigEffort = strings.Clone(effort)
		}
		return scan
	}
	needTopScan := bytes.Contains(body, []byte("reasoning")) ||
		bytes.Contains(body, []byte("output_config")) ||
		bytes.Contains(body, []byte("model")) ||
		JSONMayEscapePlainASCII(body)
	if !needTopScan {
		return scan
	}
	root := parseRawJSONView(body)
	if !root.IsObject() {
		return scan
	}
	var (
		reasoningEffort    string
		reasoningEffortTop string
		seenModel          bool
		seenReasoning      bool
		seenReasoningTop   bool
		seenOutputConfig   bool
	)
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "model":
			if !seenModel {
				seenModel = true
				scan.bodyModel = strings.Clone(strings.TrimSpace(value.String()))
			}
		case "reasoning":
			if !scan.hasExperimentalPersistent {
				if p := value.Get("experimental.persistent"); p.IsObject() || p.Type == gjson.True {
					scan.hasExperimentalPersistent = true
				}
			}
			if !seenReasoning {
				if effort := value.Get("effort"); effort.Exists() {
					seenReasoning = true
					reasoningEffort = strings.TrimSpace(effort.String())
				}
			}
		case "reasoning_effort":
			if !seenReasoningTop {
				seenReasoningTop = true
				reasoningEffortTop = strings.TrimSpace(value.String())
			}
		case "output_config":
			if !seenOutputConfig {
				if effort := value.Get("effort"); effort.Exists() {
					seenOutputConfig = true
					scan.outputConfigEffort = strings.Clone(strings.TrimSpace(effort.String()))
				}
			}
		}
		return true
	})
	if reasoningEffort != "" {
		scan.topOpenAIEffort = strings.Clone(reasoningEffort)
	} else if reasoningEffortTop != "" {
		scan.topOpenAIEffort = strings.Clone(reasoningEffortTop)
	}
	return scan
}

func canonicalRequestedReasoningEffortPtr(raw string) *string {
	canonical := NormalizeMaxReasoningEffort(raw)
	if canonical == "" {
		return nil
	}
	return &canonical
}

func evaluateRequestedReasoningEffort(
	inputEffort, topOpenAIEffort, outputConfigEffort string,
	hasExperimentalPersistent bool,
	bodyModel, effectiveTargetModel string,
	clientModelCandidates ...string,
) (effort *string, pendingPersistent bool) {
	clientIsGPT63 := hasGPT63ModelCandidate(bodyModel, clientModelCandidates...)
	targetKnown := strings.TrimSpace(effectiveTargetModel) != ""
	targetIsGPT63 := (!targetKnown && clientIsGPT63) || (targetKnown && openai.GPT63ModelID(effectiveTargetModel) != "")

	if inputEffort != "" {
		if strings.EqualFold(inputEffort, "disabled") {
			if targetIsGPT63 {
				value := ReasoningEffortPersistent
				return &value, false
			}
			return nil, !targetKnown && !clientIsGPT63
		}
		return canonicalRequestedReasoningEffortPtr(inputEffort), false
	}

	if hasExperimentalPersistent {
		if targetIsGPT63 {
			value := ReasoningEffortPersistent
			return &value, false
		}
		if !targetKnown && !clientIsGPT63 {
			pendingPersistent = true
		}
	}

	if topOpenAIEffort != "" {
		if strings.EqualFold(topOpenAIEffort, "disabled") {
			if targetIsGPT63 {
				value := ReasoningEffortPersistent
				return &value, false
			}
			return nil, pendingPersistent || (!targetKnown && !clientIsGPT63)
		}
		return canonicalRequestedReasoningEffortPtr(topOpenAIEffort), pendingPersistent
	}

	if outputConfigEffort != "" {
		return canonicalRequestedReasoningEffortPtr(outputConfigEffort), pendingPersistent
	}

	for _, model := range clientModelCandidates {
		if value := canonicalReasoningEffortFromModelSuffix(model); value != "" {
			return &value, pendingPersistent
		}
	}
	if bodyModel != "" {
		if value := canonicalReasoningEffortFromModelSuffix(bodyModel); value != "" {
			return &value, pendingPersistent
		}
	}
	return nil, pendingPersistent
}

func explicitRequestedReasoningEffortFromBody(c *gin.Context, body []byte) string {
	scan := scanRequestedReasoningEffortFields(c, body)
	isGPT63 := openai.GPT63ModelID(scan.bodyModel) != ""
	if scan.inputEffort != "" {
		if strings.EqualFold(scan.inputEffort, "disabled") && isGPT63 {
			return ReasoningEffortPersistent
		}
		return scan.inputEffort
	}
	if scan.hasExperimentalPersistent && isGPT63 {
		return ReasoningEffortPersistent
	}
	if scan.topOpenAIEffort != "" {
		if strings.EqualFold(scan.topOpenAIEffort, "disabled") && isGPT63 {
			return ReasoningEffortPersistent
		}
		return scan.topOpenAIEffort
	}
	return scan.outputConfigEffort
}

// InspectRequestedReasoningEffort extracts the client-requested effort and
// whether the request carries an unresolved persistent marker in a single scan.
func InspectRequestedReasoningEffort(c *gin.Context, body []byte, clientModel string) (effort *string, pendingPersistent bool) {
	scan := scanRequestedReasoningEffortFields(c, body)
	var candidates []string
	if strings.TrimSpace(clientModel) != "" {
		candidates = []string{clientModel}
	}
	return evaluateRequestedReasoningEffort(
		scan.inputEffort,
		scan.topOpenAIEffort,
		scan.outputConfigEffort,
		scan.hasExperimentalPersistent,
		scan.bodyModel,
		"",
		candidates...,
	)
}

// ResolveRequestedReasoningEffort extracts the client-requested effort when
// the target upstream model is already resolved (e.g. WebSocket turns): suffix
// derivation only inspects clientModel, while GPT-6.3 persistent markers check
// effectiveTargetModel (or clientModel when effectiveTargetModel is empty).
func ResolveRequestedReasoningEffort(body []byte, clientModel, effectiveTargetModel string) *string {
	scan := scanRequestedReasoningEffortFields(nil, body)
	var candidates []string
	bodyModel := scan.bodyModel
	if trimmedClient := strings.TrimSpace(clientModel); trimmedClient != "" {
		candidates = []string{trimmedClient}
		bodyModel = ""
	}
	effort, _ := evaluateRequestedReasoningEffort(
		scan.inputEffort,
		scan.topOpenAIEffort,
		scan.outputConfigEffort,
		scan.hasExperimentalPersistent,
		bodyModel,
		effectiveTargetModel,
		candidates...,
	)
	return effort
}

// CanonicalRequestedReasoningEffort extracts the client-requested effort before
// group policy rewriting and before model-family remapping (max -> xhigh).
// Empty or unknown values return nil. "max" is preserved even for models that
// later persist "xhigh".
func CanonicalRequestedReasoningEffort(c *gin.Context, body []byte, modelCandidates ...string) *string {
	scan := scanRequestedReasoningEffortFields(c, body)
	effort, _ := evaluateRequestedReasoningEffort(
		scan.inputEffort,
		scan.topOpenAIEffort,
		scan.outputConfigEffort,
		scan.hasExperimentalPersistent,
		scan.bodyModel,
		"",
		modelCandidates...,
	)
	return effort
}

func canonicalReasoningEffortFromModelSuffix(model string) string {
	if strings.TrimSpace(model) == "" {
		return ""
	}
	modelID := strings.TrimSpace(model)
	if strings.Contains(modelID, "/") {
		parts := strings.Split(modelID, "/")
		modelID = parts[len(parts)-1]
	}
	parts := strings.FieldsFunc(strings.ToLower(modelID), func(r rune) bool {
		switch r {
		case '-', '_', ' ':
			return true
		default:
			return false
		}
	})
	if len(parts) == 0 {
		return ""
	}
	return NormalizeMaxReasoningEffort(parts[len(parts)-1])
}

func extractOpenAIServiceTier(reqBody map[string]any) *string {
	if reqBody == nil {
		return nil
	}
	raw, ok := reqBody["service_tier"].(string)
	if !ok {
		return nil
	}
	return normalizeOpenAIServiceTier(raw)
}

func extractOpenAIServiceTierFromBody(c *gin.Context, body []byte) *string {
	if len(body) == 0 {
		return nil
	}
	return normalizeOpenAIServiceTier(RequestBodyTop(c, body).Get("service_tier").String())
}

func normalizeOpenAIServiceTier(raw string) *string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return nil
	}
	if value == "fast" {
		value = "priority"
	}
	// 放过 OpenAI 官方文档定义的合法 tier 值，以及 Codex/API 新增的 ultrafast。
	// Codex 客户端会发 priority、flex 或 ultrafast；直连 OpenAI SDK 的用户还会
	// 透传 auto/default/scale。真未知值仍返回 nil，由
	// normalizeResponsesBodyServiceTier 从 body 中删除。
	switch value {
	case "priority", "flex", "auto", "default", "scale", OpenAIFastTierUltrafast:
		return &value
	default:
		return nil
	}
}

// ErrInvalidOpenAIServiceTier indicates a request carried a service_tier value
// that is not a known OpenAI tier. HTTP handlers translate it into a 400
// invalid_request_error so malformed values are rejected up front instead of
// being silently stripped (which would mask the user's intent to use fast
// mode).
type ErrInvalidOpenAIServiceTier struct {
	Value string
}

func (e *ErrInvalidOpenAIServiceTier) Error() string {
	return fmt.Sprintf("invalid service_tier %q: must be one of auto, default, fast, flex, priority, scale, ultrafast", e.Value)
}

const invalidOpenAIServiceTierValueMaxLen = 64

func boundInvalidOpenAIServiceTierValue(raw string) string {
	if len(raw) <= invalidOpenAIServiceTierValueMaxLen {
		return raw
	}
	return raw[:invalidOpenAIServiceTierValueMaxLen] + "..."
}

// ValidateOpenAIServiceTierField validates the service_tier field of a raw
// OpenAI-compatible request body (/v1/responses and /v1/chat/completions).
//
//   - absent / null → valid, returns "" (field omitted keeps current behavior)
//   - "fast" → normalized to "priority" (the two are equivalent; the canonical
//     value is what reaches the OpenAI upstream)
//   - "priority" / "flex" / "auto" / "default" / "scale" / "ultrafast" → valid, returned as-is
//   - an explicitly present non-string value, an empty string, or any other
//     unknown value → *ErrInvalidOpenAIServiceTier (handler maps to HTTP 400),
//     matching OpenAI's enum validation semantics
func ValidateOpenAIServiceTierField(c *gin.Context, body []byte) (string, error) {
	tierResult := RequestBodyTop(c, body).Get("service_tier")
	if !tierResult.Exists() || tierResult.Type == gjson.Null {
		return "", nil
	}
	if tierResult.Type != gjson.String {
		return "", &ErrInvalidOpenAIServiceTier{Value: "<non-string>"}
	}
	raw := strings.TrimSpace(tierResult.String())
	if raw == "" {
		return "", &ErrInvalidOpenAIServiceTier{Value: raw}
	}
	norm := normalizedOpenAIServiceTierValue(raw)
	if norm == "" {
		return "", &ErrInvalidOpenAIServiceTier{Value: boundInvalidOpenAIServiceTierValue(raw)}
	}
	return norm, nil
}

// OpenAIFastBlockedError indicates a request was rejected by the OpenAI fast
// policy (action=block). Mirrors BetaBlockedError on the Claude side.
type OpenAIFastBlockedError struct {
	Message string
}

func (e *OpenAIFastBlockedError) Error() string { return e.Message }

// evaluateOpenAIFastPolicy returns the action and error message that should be
// applied for a request with the given account/model/service_tier. When the
// policy service is unavailable or no rule matches, it returns
// (BetaPolicyActionPass, "") so callers can short-circuit safely.
//
// Matching rules:
//   - Scope filters by account type (all / oauth / apikey / bedrock)
//   - UserIDs, when present, filters by the trusted Sub2API user that owns the API key
//   - ServiceTier must be empty (= any), "all", "missing", or equal the normalized tier
//   - ModelWhitelist narrows the rule to specific models; FallbackAction
//     handles the non-matching case (default: pass)
//   - User-specific rules take precedence over global rules; each group keeps
//     the configured first-match order
//
// 与 Claude BetaPolicy 的差异（保留首条匹配 short-circuit）：
//   - BetaPolicy 处理的是 anthropic-beta header 中的 token 集合，不同
//     规则可能针对不同 token，filter 需要累加成 set；block 则 first-match。
//   - OpenAI fast policy 操作的是单个字段 service_tier：filter 即删字段，
//     没有可累加的对象。一次请求只携带一个 service_tier，规则的 tier
//     维度天然互斥；同一 (scope, tier) 下若多条规则的 model whitelist
//     发生重叠，admin 可通过规则顺序明确意图。因此采用 first-match 而
//     非 BetaPolicy 那样的"block 覆盖 filter 覆盖 pass"语义。
func (s *OpenAIGatewayService) evaluateOpenAIFastPolicy(ctx context.Context, account *Account, model, serviceTier string) (action, errMsg string) {
	if s == nil || s.settingService == nil {
		return BetaPolicyActionPass, ""
	}
	tier := strings.ToLower(strings.TrimSpace(serviceTier))
	if tier == "" {
		return BetaPolicyActionPass, ""
	}
	settings := openAIFastPolicySettingsFromContext(ctx)
	if settings == nil {
		fetched, err := s.settingService.GetOpenAIFastPolicySettings(ctx)
		if err != nil || fetched == nil {
			return BetaPolicyActionPass, ""
		}
		settings = fetched
	}
	return evaluateOpenAIFastPolicyWithSettings(settings, openAIFastPolicyUserID(ctx), account, model, tier)
}

// shouldForceOpenAIFastPriorityForMissingTier reports whether a request that
// omitted service_tier should be upgraded to priority. This is opt-in through
// the dedicated "missing" tier matcher; legacy "all" rules continue to apply
// only to requests that explicitly selected a recognized tier.
func (s *OpenAIGatewayService) shouldForceOpenAIFastPriorityForMissingTier(ctx context.Context, account *Account, model string) bool {
	if account == nil || account.Platform != PlatformOpenAI {
		return false
	}
	action, _ := s.evaluateOpenAIFastPolicy(ctx, account, model, OpenAIFastTierMissing)
	return action == OpenAIFastPolicyActionForcePriority
}

// evaluateOpenAIFastPolicyWithSettings is the pure-function core extracted so
// long-lived sessions (e.g. WS) can prefetch settings once and avoid hitting
// the settingService on every frame. See WSSession entry and
// openAIFastPolicySettingsFromContext for the caching glue.
func evaluateOpenAIFastPolicyWithSettings(settings *OpenAIFastPolicySettings, userID int64, account *Account, model, tier string) (action, errMsg string) {
	if settings == nil {
		return BetaPolicyActionPass, ""
	}
	isOAuth := account != nil && account.IsOAuth()
	isBedrock := account != nil && account.IsBedrock()

	// 用户专属规则先于全局规则。规则组内仍按配置顺序首条命中，允许
	// 管理员为某位用户配置例外，而不被先出现的全局规则覆盖。
	for _, userScoped := range []bool{true, false} {
		for _, rule := range settings.Rules {
			if (len(rule.UserIDs) > 0) != userScoped || !openAIFastPolicyUserMatches(rule.UserIDs, userID) {
				continue
			}
			if !betaPolicyScopeMatches(rule.Scope, isOAuth, isBedrock) {
				continue
			}
			ruleTier := strings.ToLower(strings.TrimSpace(rule.ServiceTier))
			if tier == OpenAIFastTierMissing {
				if ruleTier != OpenAIFastTierMissing {
					continue
				}
			} else if ruleTier != "" && ruleTier != OpenAIFastTierAny && ruleTier != tier {
				continue
			}
			eff := BetaPolicyRule{
				Action:               rule.Action,
				ErrorMessage:         rule.ErrorMessage,
				ModelWhitelist:       rule.ModelWhitelist,
				FallbackAction:       rule.FallbackAction,
				FallbackErrorMessage: rule.FallbackErrorMessage,
			}
			return resolveRuleAction(eff, model)
		}
	}
	return BetaPolicyActionPass, ""
}

func openAIFastPolicyUserID(ctx context.Context) int64 {
	if ctx == nil {
		return 0
	}
	userID, _ := ctx.Value(ctxkey.UserID).(int64)
	if userID <= 0 {
		return 0
	}
	return userID
}

func openAIFastPolicyUserMatches(ruleUserIDs []int64, userID int64) bool {
	if len(ruleUserIDs) == 0 {
		return true
	}
	for _, ruleUserID := range ruleUserIDs {
		if ruleUserID == userID {
			return true
		}
	}
	return false
}

// openAIFastPolicyCtxKey 是 context 中预取的 OpenAIFastPolicySettings 缓存
// 键，仅用于 WebSocket 长会话内多帧复用同一份策略快照，避免每帧 DB 命中。
//
// Trade-off：策略变更不会影响当前 WS session（只影响新 session）。这是
// 有意为之 —— 对长会话来说，"策略一致性"比"立刻生效"更重要，且 Claude
// BetaPolicy 的 gin.Context 缓存也是同样取舍。需要 hot-reload 时管理员
// 可以通过踢断 session 强制刷新。
type openAIFastPolicyCtxKeyType struct{}

var openAIFastPolicyCtxKey = openAIFastPolicyCtxKeyType{}

// withOpenAIFastPolicyContext 将一份 settings 快照绑定到 context，供该 ctx
// 衍生 goroutine 中的 evaluateOpenAIFastPolicy 复用。
func withOpenAIFastPolicyContext(ctx context.Context, settings *OpenAIFastPolicySettings) context.Context {
	if ctx == nil || settings == nil {
		return ctx
	}
	return context.WithValue(ctx, openAIFastPolicyCtxKey, settings)
}

func openAIFastPolicySettingsFromContext(ctx context.Context) *OpenAIFastPolicySettings {
	if ctx == nil {
		return nil
	}
	if v, ok := ctx.Value(openAIFastPolicyCtxKey).(*OpenAIFastPolicySettings); ok {
		return v
	}
	return nil
}

func openAIGroupForcesFast(ctx context.Context, account *Account) bool {
	if ctx == nil || account == nil || account.Platform != PlatformOpenAI {
		return false
	}
	group, _ := ctx.Value(ctxkey.Group).(*Group)
	return IsGroupContextValid(group) && groupSupportsOpenAIFast(group.Platform) && group.ForceOpenAIFast
}

// applyOpenAIFastPolicyToBody applies the OpenAI fast policy to a raw request
// body. When action=filter it removes the service_tier field; when
// action=block it returns (body, *OpenAIFastBlockedError). On pass it
// normalizes the service_tier value (e.g. client alias "fast" → "priority").
// action=force_priority rewrites any matched known tier to "priority". Before
// the global policy is evaluated, a trusted request Group with
// ForceOpenAIFast enabled unconditionally sets service_tier to "priority".
// The global policy remains authoritative and may still pass, filter, or block
// that final value.
//
// Rationale for normalize-on-pass: chat-completions / messages 入口在调用本
// 函数之前已经通过 normalizeResponsesBodyServiceTier 把 service_tier 归一化
// 到了上游可识别值；passthrough（OpenAI 自动透传） / native /responses 等
// 入口没有这一前置步骤，pass 路径下若不在此处归一化，"fast" 就会被原样
// 透传到 OpenAI 上游导致 400/拒绝。把归一化收敛到本函数，所有入口行为一致。
func (s *OpenAIGatewayService) applyOpenAIFastPolicyToBody(ctx context.Context, account *Account, model string, body []byte) ([]byte, error) {
	if len(body) == 0 {
		return body, nil
	}
	if openAIGroupForcesFast(ctx, account) {
		updated, err := sjson.SetBytes(body, "service_tier", OpenAIFastTierPriority)
		if err != nil {
			return body, fmt.Errorf("force group service_tier priority on body: %w", err)
		}
		body = updated
	}
	rawTier := gjson.GetBytes(body, "service_tier").String()
	if rawTier == "" {
		if s.shouldForceOpenAIFastPriorityForMissingTier(ctx, account, model) {
			updated, err := sjson.SetBytes(body, "service_tier", OpenAIFastTierPriority)
			if err != nil {
				return body, fmt.Errorf("force missing service_tier priority on body: %w", err)
			}
			return updated, nil
		}
		return body, nil
	}
	normTier := normalizedOpenAIServiceTierValue(rawTier)
	if normTier == "" {
		return body, nil
	}
	action, errMsg := s.evaluateOpenAIFastPolicy(ctx, account, model, normTier)
	switch action {
	case BetaPolicyActionBlock:
		msg := errMsg
		if msg == "" {
			msg = fmt.Sprintf("openai service_tier=%s is not allowed for model %s", normTier, model)
		}
		return body, &OpenAIFastBlockedError{Message: msg}
	case BetaPolicyActionFilter:
		trimmed, err := sjson.DeleteBytes(body, "service_tier")
		if err != nil {
			return body, fmt.Errorf("strip service_tier from body: %w", err)
		}
		return trimmed, nil
	case OpenAIFastPolicyActionForcePriority:
		updated, err := sjson.SetBytes(body, "service_tier", OpenAIFastTierPriority)
		if err != nil {
			return body, fmt.Errorf("force service_tier priority on body: %w", err)
		}
		return updated, nil
	default:
		// pass：把别名（如 "fast"）写回为规范值（"priority"）。
		if normTier == rawTier {
			return body, nil
		}
		updated, err := sjson.SetBytes(body, "service_tier", normTier)
		if err != nil {
			return body, fmt.Errorf("normalize service_tier on pass: %w", err)
		}
		return updated, nil
	}
}

// writeOpenAIFastPolicyBlockedResponse writes a 403 JSON response for a
// request blocked by the OpenAI fast policy.
func writeOpenAIFastPolicyBlockedResponse(c *gin.Context, err *OpenAIFastBlockedError) {
	if c == nil || err == nil {
		return
	}
	MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
	// body-signal compact 心跳可能已把响应头提交为 200（长排队后才进入
	// Forward），此时以 response.failed 终止事件回传；未提交时先停拍再写
	// JSON，保持原状态码语义（#3887）。
	if StopOpenAICompactSSEKeepaliveCommitted(c) {
		writeOpenAICompactSSEFailureMessage(c, http.StatusForbidden, "permission_error", err.Message)
		return
	}
	c.JSON(http.StatusForbidden, gin.H{
		"error": gin.H{
			"type":    "permission_error",
			"message": err.Message,
		},
	})
}

// applyOpenAIFastPolicyToWSResponseCreate evaluates the OpenAI fast policy
// against a single client→upstream WebSocket frame whose top-level
// "type"=="response.create". It mirrors the HTTP-side
// applyOpenAIFastPolicyToBody contract but operates on a Realtime/Responses
// WS payload:
//
//   - pass: keeps service_tier, normalizing aliases such as "fast" to "priority"
//   - filter: returns a copy with top-level service_tier removed
//   - force_priority: keeps service_tier and rewrites it to "priority"
//   - block: returns (frame, *OpenAIFastBlockedError)
//   - Group ForceOpenAIFast: sets priority first, then applies the global rule
//
// Only frames whose "type" field strictly equals "response.create" are
// inspected/mutated. Any other frame type — including the empty string —
// passes through untouched. The OpenAI Realtime client-event spec requires
// "type" to be set, so an empty type is treated as a malformed frame we do
// not police; the upstream is the source of truth for rejecting it.
//
// service_tier lives at the top level of response.create — same as the
// Responses HTTP body shape (see openai_gateway_chat_completions.go:304 +
// extractOpenAIServiceTierFromBody at line 5593, and the test fixture at
// openai_ws_forwarder_ingress_session_test.go:402). We therefore only need
// to inspect / strip the top-level field; there is no nested form in the
// schema today.
//
// The caller is responsible for choosing the upstream model passed in —
// this helper does not re-derive it.
func (s *OpenAIGatewayService) applyOpenAIFastPolicyToWSResponseCreate(
	ctx context.Context,
	account *Account,
	model string,
	frame []byte,
) ([]byte, *OpenAIFastBlockedError, error) {
	if len(frame) == 0 {
		return frame, nil, nil
	}
	if conflictErr := validateOpenAIWSFrameConflicts(frame); conflictErr != nil {
		return frame, nil, conflictErr
	}
	frameType := strings.TrimSpace(gjson.GetBytes(frame, "type").String())
	// Strict match: only response.create is policy-checked. Empty / other
	// types pass through untouched so we never accidentally strip fields
	// from response.cancel, conversation.item.create, or any future
	// client-event the spec adds. The Realtime spec requires "type" on
	// every client event, so an empty type is malformed input — let the
	// upstream reject it rather than guessing at our layer.
	if frameType != "response.create" {
		return frame, nil, nil
	}
	if openAIGroupForcesFast(ctx, account) {
		updated, err := sjson.SetBytes(frame, "service_tier", OpenAIFastTierPriority)
		if err != nil {
			return frame, nil, fmt.Errorf("force group service_tier priority in ws frame: %w", err)
		}
		frame = updated
	}
	rawTier := gjson.GetBytes(frame, "service_tier").String()
	if rawTier == "" {
		if s.shouldForceOpenAIFastPriorityForMissingTier(ctx, account, model) {
			updated, err := sjson.SetBytes(frame, "service_tier", OpenAIFastTierPriority)
			if err != nil {
				return frame, nil, fmt.Errorf("force missing service_tier priority in ws frame: %w", err)
			}
			return updated, nil, nil
		}
		return frame, nil, nil
	}
	normTier := normalizedOpenAIServiceTierValue(rawTier)
	if normTier == "" {
		return frame, nil, nil
	}
	action, errMsg := s.evaluateOpenAIFastPolicy(ctx, account, model, normTier)
	switch action {
	case BetaPolicyActionBlock:
		msg := errMsg
		if msg == "" {
			msg = fmt.Sprintf("openai service_tier=%s is not allowed for model %s", normTier, model)
		}
		return frame, &OpenAIFastBlockedError{Message: msg}, nil
	case BetaPolicyActionFilter:
		trimmed, err := sjson.DeleteBytes(frame, "service_tier")
		if err != nil {
			return frame, nil, fmt.Errorf("strip service_tier from ws frame: %w", err)
		}
		return trimmed, nil, nil
	case OpenAIFastPolicyActionForcePriority:
		updated, err := sjson.SetBytes(frame, "service_tier", OpenAIFastTierPriority)
		if err != nil {
			return frame, nil, fmt.Errorf("force service_tier priority in ws frame: %w", err)
		}
		return updated, nil, nil
	default:
		if normTier == rawTier {
			return frame, nil, nil
		}
		updated, err := sjson.SetBytes(frame, "service_tier", normTier)
		if err != nil {
			return frame, nil, fmt.Errorf("normalize service_tier in ws frame: %w", err)
		}
		return updated, nil, nil
	}
}

// newOpenAIFastPolicyWSEventID returns a Realtime-style event_id for a
// server-emitted error event. Matches the loose "evt_<rand>" convention used
// by upstream Realtime servers; the exact value is not load-bearing and is
// only required for client-side log correlation. We reuse the existing
// google/uuid dependency rather than pulling a new one.
func newOpenAIFastPolicyWSEventID() string {
	id, err := uuid.NewRandom()
	if err != nil {
		// Extremely unlikely; fall back to a fixed prefix so the field is
		// still non-empty and the schema stays self-consistent.
		return "evt_openai_fast_policy"
	}
	// Strip dashes so it visually matches "evt_<hex>" rather than UUID v4
	// canonical form, mirroring what real Realtime traces look like.
	return "evt_" + strings.ReplaceAll(id.String(), "-", "")
}

// buildOpenAIFastPolicyBlockedWSEvent renders an OpenAI Realtime/Responses
// style "error" event payload for a request blocked by the OpenAI fast
// policy. The shape mirrors Realtime error events as observed in upstream
// traces and per the spec's server "error" event:
//
//	{
//	  "event_id": "evt_<random>",
//	  "type": "error",
//	  "error": {
//	    "type": "invalid_request_error",
//	    "code": "policy_violation",
//	    "message": "..."
//	  }
//	}
//
// event_id lets clients correlate the rejection in their logs; "code" gives
// programmatic clients a stable identifier (HTTP-side equivalent is the
// 403 permission_error JSON body).
func buildOpenAIFastPolicyBlockedWSEvent(err *OpenAIFastBlockedError) []byte {
	if err == nil {
		return nil
	}
	eventID := newOpenAIFastPolicyWSEventID()
	payload, mErr := json.Marshal(map[string]any{
		"event_id": eventID,
		"type":     "error",
		"error": map[string]any{
			"type":    "invalid_request_error",
			"code":    "policy_violation",
			"message": err.Message,
		},
	})
	if mErr != nil {
		// Fallback to a minimal hand-rolled payload; Marshal of the literal
		// shape above should never fail in practice.
		return []byte(`{"event_id":"` + eventID + `","type":"error","error":{"type":"invalid_request_error","code":"policy_violation","message":"openai fast policy blocked this request"}}`)
	}
	return payload
}

func openAIRequestBodyMayContainImageInput(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	input := gjson.GetBytes(body, "input")
	messages := gjson.GetBytes(body, "messages.#-1")
	return openAIJSONValueMayContainImageInput(input) || openAIJSONValueMayContainImageInput(messages)
}

const openAIRequestBodyMaxJSONWalkDepth = 64

func openAIJSONValueMayContainImageInput(value gjson.Result) bool {
	return openAIJSONValueMayContainImageInputDepth(value, 0)
}

func openAIJSONValueMayContainImageInputDepth(value gjson.Result, depth int) bool {
	if !value.Exists() {
		return false
	}
	if depth >= openAIRequestBodyMaxJSONWalkDepth {
		return true
	}
	if value.IsArray() {
		found := false
		value.ForEach(func(_, item gjson.Result) bool {
			if openAIJSONValueMayContainImageInputDepth(item, depth+1) {
				found = true
				return false
			}
			return true
		})
		return found
	}
	if value.IsObject() {
		if strings.TrimSpace(value.Get("type").String()) == "input_image" || value.Get("image_url").Exists() {
			return true
		}
		return openAIJSONValueMayContainImageInputDepth(value.Get("content"), depth+1)
	}
	return false
}

func openAIRequestBodyMayContainEmptyBase64InputImage(c *gin.Context, body []byte) bool {
	if len(body) == 0 || !openAIRequestBodyMayContainInputImageToken(body) {
		return false
	}
	var input gjson.Result
	if c != nil {
		input = RequestBodyTop(c, body).Get("input")
	} else {
		input = gjson.Get(jsonView(body), "input")
	}
	if !input.Exists() {
		return false
	}
	return openAIRawMayContainEmptyBase64InputImage(input.Raw, 0)
}

func openAIRequestBodyMayContainInputImageToken(body []byte) bool {
	if bytes.Contains(body, []byte("input_image")) {
		return true
	}
	// JSON 字符串任意字符都可能被 unicode escape，遇到 \u 时交给 gjson 解码后的结构扫描兜底。
	return bytes.Contains(body, []byte("\\u"))
}

func openAIJSONValueMayContainEmptyBase64InputImage(value gjson.Result) bool {
	if !value.Exists() {
		return false
	}
	return openAIRawMayContainEmptyBase64InputImage(value.Raw, 0)
}

func openAIRawMayContainEmptyBase64InputImage(raw string, depth int) bool {
	i := jsonSkipSpace(raw, 0)
	if i >= len(raw) {
		return false
	}
	raw = raw[i:]
	if !strings.Contains(raw, "input_image") && !strings.Contains(raw, "\\u") {
		return false
	}
	if !strings.Contains(raw, "data:") && !strings.Contains(raw, "\\u") {
		return false
	}
	return openAIRawMayContainEmptyBase64InputImageWalk(raw, depth)
}

func openAIRawMayContainEmptyBase64InputImageWalk(raw string, depth int) bool {
	if len(raw) == 0 {
		return false
	}
	if depth >= openAIRequestBodyMaxJSONWalkDepth {
		// Fail closed: stop recursing instead of falling back to unbounded gjson.ForEach (O(D^2) CPU DoS).
		// Returning true lets the linear O(N) stdlib json.Unmarshal sanitizer inspect the body safely.
		return true
	}
	switch raw[0] {
	case '[':
		found := false
		ok := jsonForEachElement(raw, func(elem string) bool {
			if openAIRawMayContainEmptyBase64InputImageWalk(elem, depth+1) {
				found = true
				return false
			}
			return true
		})
		if !ok {
			return openAIJSONValueMayContainEmptyBase64InputImageGJSONDepth(gjson.Parse(raw), depth)
		}
		return found
	case '{':
		var typeRaw, imageURLRaw, contentRaw string
		var hasType, hasImageURL, hasContent bool
		ok := jsonForEachMember(raw, func(key, val string) bool {
			switch key {
			case "type":
				if !hasType {
					typeRaw = val
					hasType = true
				}
			case "image_url":
				if !hasImageURL {
					imageURLRaw = val
					hasImageURL = true
				}
			case "content":
				if !hasContent {
					contentRaw = val
					hasContent = true
				}
			}
			return true
		})
		if !ok {
			return openAIJSONValueMayContainEmptyBase64InputImageGJSONDepth(gjson.Parse(raw), depth)
		}
		if hasType && len(typeRaw) > 0 && typeRaw[0] == '"' {
			isInputImage := typeRaw == `"input_image"`
			if !isInputImage {
				isInputImage = strings.TrimSpace(jsonRawStringValue(typeRaw)) == "input_image"
			}
			if isInputImage && hasImageURL && len(imageURLRaw) > 0 && imageURLRaw[0] == '"' {
				if isEmptyBase64DataURI(jsonRawStringValue(imageURLRaw)) {
					return true
				}
			}
		}
		if hasContent && len(contentRaw) > 0 && (contentRaw[0] == '[' || contentRaw[0] == '{') {
			return openAIRawMayContainEmptyBase64InputImageWalk(contentRaw, depth+1)
		}
		return false
	default:
		return false
	}
}

func openAIJSONValueMayContainEmptyBase64InputImageGJSONDepth(value gjson.Result, depth int) bool {
	if !value.Exists() {
		return false
	}
	if depth >= openAIRequestBodyMaxJSONWalkDepth {
		return true
	}
	if value.IsArray() {
		found := false
		value.ForEach(func(_, item gjson.Result) bool {
			if openAIJSONValueMayContainEmptyBase64InputImageGJSONDepth(item, depth+1) {
				found = true
				return false
			}
			return true
		})
		return found
	}
	if value.IsObject() {
		if strings.TrimSpace(value.Get("type").String()) == "input_image" && isEmptyBase64DataURI(value.Get("image_url").String()) {
			return true
		}
		return openAIJSONValueMayContainEmptyBase64InputImageGJSONDepth(value.Get("content"), depth+1)
	}
	return false
}

func sanitizeEmptyBase64InputImagesInOpenAIBody(c *gin.Context, body []byte) ([]byte, bool, error) {
	if !openAIRequestBodyMayContainEmptyBase64InputImage(c, body) {
		return body, false, nil
	}

	var reqBody map[string]any
	if err := json.Unmarshal(body, &reqBody); err != nil {
		return body, false, fmt.Errorf("sanitize request body: %w", err)
	}
	if !sanitizeEmptyBase64InputImagesInOpenAIRequestBodyMap(reqBody) {
		return body, false, nil
	}
	normalized, err := marshalOpenAIUpstreamJSON(reqBody)
	if err != nil {
		return body, false, fmt.Errorf("serialize sanitized request body: %w", err)
	}
	return normalized, true, nil
}

func sanitizeEmptyBase64InputImagesInOpenAIRequestBodyMap(reqBody map[string]any) bool {
	if reqBody == nil {
		return false
	}
	input, ok := reqBody["input"]
	if !ok {
		return false
	}
	normalizedInput, changed := sanitizeEmptyBase64InputImagesInOpenAIInput(input)
	if !changed {
		return false
	}
	reqBody["input"] = normalizedInput
	return true
}

func sanitizeEmptyBase64InputImagesInOpenAIInput(input any) (any, bool) {
	items, ok := input.([]any)
	if !ok {
		return input, false
	}

	normalizedItems := make([]any, 0, len(items))
	changed := false
	for _, item := range items {
		itemMap, ok := item.(map[string]any)
		if !ok {
			normalizedItems = append(normalizedItems, item)
			continue
		}
		if shouldDropEmptyBase64InputImagePart(itemMap) {
			changed = true
			continue
		}
		content, ok := itemMap["content"]
		if !ok {
			normalizedItems = append(normalizedItems, itemMap)
			continue
		}
		parts, ok := content.([]any)
		if !ok {
			normalizedItems = append(normalizedItems, itemMap)
			continue
		}

		normalizedParts := make([]any, 0, len(parts))
		itemChanged := false
		for _, part := range parts {
			if shouldDropEmptyBase64InputImagePart(part) {
				changed = true
				itemChanged = true
				continue
			}
			normalizedParts = append(normalizedParts, part)
		}
		if itemChanged {
			if len(normalizedParts) == 0 {
				continue
			}
			itemMap["content"] = normalizedParts
		}
		normalizedItems = append(normalizedItems, itemMap)
	}
	if !changed {
		return input, false
	}
	return normalizedItems, true
}

func shouldDropEmptyBase64InputImagePart(part any) bool {
	partMap, ok := part.(map[string]any)
	if !ok {
		return false
	}
	typeValue, _ := partMap["type"].(string)
	if strings.TrimSpace(typeValue) != "input_image" {
		return false
	}
	imageURL, _ := partMap["image_url"].(string)
	return isEmptyBase64DataURI(imageURL)
}

func isEmptyBase64DataURI(raw string) bool {
	if !strings.HasPrefix(raw, "data:") {
		return false
	}
	rest := strings.TrimPrefix(raw, "data:")
	semicolonIdx := strings.Index(rest, ";")
	if semicolonIdx < 0 {
		return false
	}
	rest = rest[semicolonIdx+1:]
	if !strings.HasPrefix(rest, "base64,") {
		return false
	}
	return strings.TrimSpace(strings.TrimPrefix(rest, "base64,")) == ""
}

func getOpenAIRequestBodyMap(_ *gin.Context, body []byte) (map[string]any, error) {
	var reqBody map[string]any
	if err := decodeOpenAIJSONUseNumber(body, &reqBody); err != nil {
		return nil, fmt.Errorf("parse request: %w", err)
	}
	return reqBody, nil
}

// extractOpenAIReasoningEffort 的模型候选语义同 extractOpenAIReasoningEffortFromBody。
func extractOpenAIReasoningEffort(reqBody map[string]any, modelCandidates ...string) *string {
	if value, present := getOpenAIReasoningEffortFromReqBody(reqBody, firstNonEmpty(modelCandidates...)); present {
		if value == "" {
			return nil
		}
		return &value
	}

	value := deriveOpenAIReasoningEffortFromModelCandidates(modelCandidates)
	if value == "" {
		return nil
	}
	return &value
}

func CanonicalRequestedReasoningEffortFromReqBody(reqBody map[string]any, modelCandidates ...string) *string {
	if reqBody == nil {
		return CanonicalRequestedReasoningEffort(nil, nil, modelCandidates...)
	}
	inputEffort := latestResponsesInputEffortFromMap(reqBody, nil)
	topOpenAI := ""
	if reasoning, ok := reqBody["reasoning"].(map[string]any); ok {
		if effort, ok := reasoning["effort"].(string); ok {
			topOpenAI = strings.TrimSpace(effort)
		}
	}
	if topOpenAI == "" {
		if effort, ok := reqBody["reasoning_effort"].(string); ok {
			topOpenAI = strings.TrimSpace(effort)
		}
	}
	outputConfigEffort := ""
	if outputCfg, ok := reqBody["output_config"].(map[string]any); ok {
		if effort, ok := outputCfg["effort"].(string); ok {
			outputConfigEffort = strings.TrimSpace(effort)
		}
	}
	bodyModel, _ := reqBody["model"].(string)
	bodyModel = strings.TrimSpace(bodyModel)
	effort, _ := evaluateRequestedReasoningEffort(
		inputEffort,
		topOpenAI,
		outputConfigEffort,
		hasExperimentalPersistentInMap(reqBody),
		bodyModel,
		"",
		modelCandidates...,
	)
	return effort
}

func normalizeOpenAIUsageReasoningEffort(raw, model string) string {
	if isGPT63PersistentEffort(model, raw) {
		return ReasoningEffortPersistent
	}
	return normalizeOpenAIReasoningEffortForModel(raw, model)
}

func normalizeOpenAIReasoningEffort(raw string) string {
	switch NormalizeMaxReasoningEffort(raw) {
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "ultra":
		return "ultra"
	case "xhigh", "max":
		return "xhigh"
	default:
		// Only store known effort levels for now to keep UI consistent.
		return ""
	}
}

func normalizeOpenAIReasoningEffortForModel(raw, model string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.EqualFold(trimmed, "persistent") {
		return "persistent"
	}
	if strings.EqualFold(trimmed, "disabled") && openai.GPT63ModelID(model) != "" {
		return "persistent"
	}
	if strings.EqualFold(trimmed, "max") && supportsOpenAIReasoningEffortMax(model) {
		return "max"
	}
	return normalizeOpenAIReasoningEffort(raw)
}

// supportsOpenAIReasoningEffortMax reports model families whose upstream scale
// has a distinct max level. Other models keep the legacy max -> xhigh behavior.
func supportsOpenAIReasoningEffortMax(model string) bool {
	if isOpenAIGPT6Model(model) || isOpenAIGPT56Model(model) {
		return true
	}

	normalized := strings.ToLower(lastOpenAIModelSegment(model))
	normalized = strings.ReplaceAll(normalized, "_", "-")
	switch {
	case normalized == "minimax-m4":
		return true
	case strings.HasPrefix(normalized, "deepseek-v4"), strings.HasPrefix(normalized, "deepseek-flash"):
		// deepseek-flash（DeepSeek-V4.1-Flash）与 v4 系同用 low/high/max。官方 #6783 把 flash 丢掉了，二开要留。
		return true
	case strings.HasPrefix(normalized, "glm-"):
		return true
	case strings.HasPrefix(normalized, "kimi-"), strings.HasPrefix(normalized, "moonshot-"):
		return true
	case normalized == "k3" || strings.HasPrefix(normalized, "k3-") || isKimiK31Model(normalized):
		return true
	default:
		return false
	}
}

// validateGPT61SolCompatRequest runs after model mapping, before conversion can
// discard unsupported explicit effort selections or disabled thinking.
func validateGPT61SolCompatRequest(body []byte, model string) error {
	return validateGPT61RawEffort(body, model)
}

func validateGPT61RawEffort(body []byte, model string) error {
	if len(body) == 0 {
		return nil
	}
	if !openai.IsGPT61SolModelSpelling(model) && !openai.IsGPT61TerraModelSpelling(model) && openai.GPT62ModelID(model) == "" && openai.GPT63ModelID(model) == "" {
		return nil
	}
	var (
		reasoningRaw       string
		reasoningEffortRaw string
		outputConfigRaw    string
		thinkingRaw        string
		modelRaw           string
		seenReasoning      bool
		seenReasonEffort   bool
		seenOutputConfig   bool
		seenThinking       bool
		seenModel          bool
		dup                bool
	)
	if jsonForEachMember(jsonView(body), func(k, v string) bool {
		switch k {
		case "reasoning":
			if seenReasoning {
				dup = true
				return false
			}
			seenReasoning = true
			reasoningRaw = v
		case "reasoning_effort":
			if seenReasonEffort {
				dup = true
				return false
			}
			seenReasonEffort = true
			reasoningEffortRaw = v
		case "output_config":
			if seenOutputConfig {
				dup = true
				return false
			}
			seenOutputConfig = true
			outputConfigRaw = v
		case "thinking":
			if seenThinking {
				dup = true
				return false
			}
			seenThinking = true
			thinkingRaw = v
		case "model":
			if seenModel {
				dup = true
				return false
			}
			seenModel = true
			modelRaw = v
		}
		return true
	}) && !dup {
		if seenReasoning && len(reasoningRaw) > 0 && reasoningRaw[0] == '{' {
			if err := openai.ValidateGPT61ReasoningEffort(model, gjson.Get(reasoningRaw, "effort").String()); err != nil {
				return err
			}
		}
		if seenReasonEffort {
			val := gjson.Parse(reasoningEffortRaw).String()
			if err := openai.ValidateGPT61ReasoningEffort(model, val); err != nil {
				return err
			}
		}
		if seenOutputConfig && len(outputConfigRaw) > 0 && outputConfigRaw[0] == '{' {
			if err := openai.ValidateGPT61ReasoningEffort(model, gjson.Get(outputConfigRaw, "effort").String()); err != nil {
				return err
			}
		}
		if seenThinking && len(thinkingRaw) > 0 && thinkingRaw[0] == '{' && gjson.Get(thinkingRaw, "type").String() == "disabled" {
			return openai.ValidateGPT61ReasoningEffort(model, "none")
		}
		if seenModel {
			requestedModel := gjson.Parse(modelRaw).String()
			lower := strings.ToLower(requestedModel)
			for _, effort := range []string{"none", "minimal"} {
				if strings.HasSuffix(lower, "-"+effort) {
					return openai.ValidateGPT61ReasoningEffort(model, effort)
				}
			}
		}
		return nil
	}
	view := jsonView(body)
	for _, path := range []string{"reasoning.effort", "reasoning_effort", "output_config.effort"} {
		if err := openai.ValidateGPT61ReasoningEffort(model, gjson.Get(view, path).String()); err != nil {
			return err
		}
	}
	if gjson.Get(view, "thinking.type").String() == "disabled" {
		return openai.ValidateGPT61ReasoningEffort(model, "none")
	}
	requestedModel := gjson.Get(view, "model").String()
	for _, effort := range []string{"none", "minimal"} {
		if strings.HasSuffix(strings.ToLower(requestedModel), "-"+effort) {
			return openai.ValidateGPT61ReasoningEffort(model, effort)
		}
	}
	return nil
}

// servedByDeepSeek reports whether this request is answered by a DeepSeek
// backend. A relay registered as an openai account still enforces DeepSeek's
// thinking-mode contract, so the model name has to count too.
func servedByDeepSeek(account *Account, requestBody map[string]any) bool {
	if account != nil && account.Platform == PlatformDeepseek {
		return true
	}
	model, _ := requestBody["model"].(string)
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "deepseek")
}

// servedByDeepSeekBody is servedByDeepSeek for the raw body, used before the
// request is decoded.
func servedByDeepSeekBody(account *Account, body []byte) bool {
	if account != nil && account.Platform == PlatformDeepseek {
		return true
	}
	model := strings.ToLower(strings.TrimSpace(gjson.GetBytes(body, "model").String()))
	return strings.HasPrefix(model, "deepseek")
}
