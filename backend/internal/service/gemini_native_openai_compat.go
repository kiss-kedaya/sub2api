package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/googleapi"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (s *GeminiMessagesCompatService) forwardGeminiNativeViaOpenAICompat(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	originalModel string,
	action string,
	stream bool,
	body []byte,
) (*ForwardResult, error) {
	start := time.Now()
	if s == nil || s.httpUpstream == nil {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "OpenAI-compatible Gemini upstream is not configured")
	}
	apiKey := strings.TrimSpace(account.GetCredential("api_key"))
	if apiKey == "" {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "gemini api_key not configured")
	}
	protocol := APIProtocolChatCompletions
	if account.usesNativeResponsesUpstream() {
		protocol = APIProtocolResponses
	}
	baseURL := strings.TrimSpace(account.GetCNProtocolBaseURL(protocol))
	if baseURL == "" {
		baseURL = strings.TrimSpace(account.GetCredential("base_url"))
	}
	if baseURL == "" {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "OpenAI-compatible Gemini base_url is not configured")
	}
	normalizedBaseURL, err := s.validateUpstreamBaseURL(baseURL)
	if err != nil {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Invalid Gemini upstream base_url")
	}
	baseURL = normalizedBaseURL
	mappedModel := account.GetMappedModel(originalModel)
	if action == "countTokens" {
		return s.writeGeminiCountTokensFromBody(c, mappedModel, body)
	}

	chatBody, err := geminiNativeRequestToChatCompletionsWithOptions(mappedModel, body, stream, protocol == APIProtocolResponses)
	if err != nil {
		return nil, s.writeGoogleError(c, http.StatusBadRequest, err.Error())
	}
	endpoint := "/v1/chat/completions"
	if protocol == APIProtocolResponses {
		var chatRequest apicompat.ChatCompletionsRequest
		if err := json.Unmarshal(chatBody, &chatRequest); err != nil {
			return nil, s.writeGoogleError(c, http.StatusBadRequest, "Invalid Gemini request")
		}
		request, err := apicompat.ChatCompletionsToResponses(&chatRequest)
		if err != nil {
			return nil, s.writeGoogleError(c, http.StatusBadRequest, "Invalid Gemini request")
		}
		// The shared converter defaults to Codex streaming and a minimum budget.
		// Gemini relays support the requested mode and exact generation limit.
		request.Stream = stream
		request.MaxOutputTokens = chatRequest.MaxTokens
		request.Include = nil
		chatBody, err = json.Marshal(request)
		if err != nil {
			return nil, err
		}
		endpoint = "/v1/responses"
	}
	capProto := incompleteProtocolOpenAIChat
	if protocol == APIProtocolResponses {
		capProto = incompleteProtocolOpenAIResponses
	}
	chatBody = applyOutboundMaxOutputTokensCap(ctx, c, s.settingServiceForOutboundCap(), nil, account, chatBody, capProto, mappedModel, originalModel)
	skipSearchFnNames := declaredClientFunctionToolNames(nil, chatBody)
	countHostedSearch := protocol == APIProtocolResponses && openAINativeSearchBillingApplies(account)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	SetActualOpenAIUpstreamEndpoint(c, endpoint)
	fullURL := buildOpenAIEndpointURL(baseURL, endpoint)
	attemptCtx, attemptTrace := trackGeminiAttempt(ctx)
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, fullURL, bytes.NewReader(chatBody))
	if err != nil {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	req = applySelfOperatedAccountOutboundGuard(req, account)
	resp, err := s.httpUpstream.Do(req, proxyURL, account.ID, account.Concurrency)
	releaseUpstreamRequestPayload(req, resp)
	if err != nil {
		if geminiClientGoneCtx(ctx, c) {
			clientErr := ctx.Err()
			if clientErr == nil && c != nil && c.Request != nil {
				clientErr = c.Request.Context().Err()
			}
			if geminiClientCancelDispatched(ctx, c, err, attemptTrace) {
				return geminiClientGoneForwardResultForProtocol(
					"gemini_usage.client_gone_estimated", account, body, originalModel, mappedModel, stream, start, incompleteProtocolGemini,
				), clientErr
			}
			return nil, clientErr
		}
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Failed to contact Gemini upstream")
	}
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	defer closeBody()
	if resp.StatusCode >= 400 {
		stopErrClosing := context.AfterFunc(ctx, closeBody)
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		stopErrClosing()
		if geminiClientGoneCtx(ctx, c) {
			clientErr := ctx.Err()
			if clientErr == nil && c != nil && c.Request != nil {
				clientErr = c.Request.Context().Err()
			}
			return nil, clientErr
		}
		defer GuardUpstreamFinancialError(c, resp.StatusCode, errBody)()
		return nil, s.writeGoogleError(c, resp.StatusCode, sanitizeUpstreamErrorMessage(extractGeminiBridgeErrorMessage(errBody)))
	}

	if stream {
		// Close a blocked read on cancellation, including custom upstream transports.
		stopClosing := context.AfterFunc(ctx, closeBody)
		defer stopClosing()
		var estimatedInputTokens int
		var hasEstimatedInputTokens bool
		var requestedMaxOutputTokens int
		var popRelease func()
		ctx, popRelease = PushServiceRequestBodyRelease(ctx, c, func(_ *Account) {
			if len(body) > 0 {
				requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(body, incompleteProtocolGemini)
				estimatedInputTokens = estimateRequestInputTokensForProtocol(body, incompleteProtocolGemini, mappedModel, originalModel)
				hasEstimatedInputTokens = true
			} else if len(chatBody) > 0 {
				requestedMaxOutputTokens = extractRequestedMaxOutputTokensForProtocol(chatBody, incompleteProtocolForEndpoint(endpoint))
			}
			body = nil
			chatBody = nil
		})
		TriggerRequestBodyRelease(ctx, c, account)
		keepaliveInterval := time.Duration(0)
		if isGeminiBridgeUpstreamSSEResponse(resp) {
			keepaliveInterval = s.streamKeepaliveInterval()
		}
		result, outputTokens, hasFinalOutput, err := s.pipeOpenAIStreamAsGemini(ctx, c, resp.Body, mappedModel, protocol, start, countHostedSearch, skipSearchFnNames, keepaliveInterval)
		popRelease()
		result.RequestID = resp.Header.Get("x-request-id")
		result.UpstreamHeaders = resp.Header
		result.Duration = time.Since(start)
		if result.ClientDisconnect || isBalanceHoldTopUpError(err) {
			event := "gemini_usage.client_gone_estimated"
			if !result.ClientDisconnect {
				event = "gemini_usage.balance_abort_estimated"
			}
			applyIncompleteGeminiUsageWithCapForProtocol(event, account, mappedModel, &result.Usage, outputTokens, body, estimatedInputTokens, hasEstimatedInputTokens, requestedMaxOutputTokens, hasFinalOutput, incompleteProtocolGemini, originalModel)
		}
		return result, err
	}
	stopBufferedClosing := context.AfterFunc(ctx, closeBody)
	defer stopBufferedClosing()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil {
		if geminiClientGoneCtx(ctx, c) {
			clientErr := ctx.Err()
			if clientErr == nil && c != nil && c.Request != nil {
				clientErr = c.Request.Context().Err()
			}
			res := geminiClientGoneForwardResultForProtocol(
				"gemini_usage.client_gone_estimated", account, body, originalModel, mappedModel, false, start, incompleteProtocolGemini,
			)
			if res != nil && resp != nil {
				// Preserve upstream headers so usage_logs.upstream_request_id is
				// populated without overwriting res.RequestID (which can carry
				// billing dedup semantics).
				res.UpstreamHeaders = resp.Header
			}
			return res, clientErr
		}
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Invalid Gemini upstream response")
	}
	if len(raw) > 8<<20 || !json.Valid(raw) {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Invalid Gemini upstream response")
	}
	usage, _ := extractOpenAIUsageFromJSONBytes(raw)
	result := &ForwardResult{
		RequestID: resp.Header.Get("x-request-id"), UpstreamHeaders: resp.Header,
		Model: mappedModel, UpstreamModel: mappedModel, Usage: geminiBridgeClaudeUsage(usage),
		Duration: time.Since(start),
	}
	if status, explicitError := geminiBridgeFailureStatus(raw, "", gjson.ParseBytes(raw), false); status != 0 {
		defer GuardUpstreamFinancialError(c, status, raw)()
		result.NonBillableUpstreamError = explicitError && geminiBridgeNonBillableFailure(raw)
		result.PolicyRefusalBilled = !geminiBridgeNonBillableFailure(raw)
		result.IncompleteStream = !result.NonBillableUpstreamError
		return result, s.writeGoogleError(c, status, sanitizeUpstreamErrorMessage(extractGeminiBridgeErrorMessage(raw)))
	}
	usageMetadata := geminiBridgeUsageMetadata(usage, geminiBridgeUsageObject(raw))
	var grounding map[string]any
	if protocol == APIProtocolResponses {
		if countHostedSearch {
			result.SearchCount = countNativeSearchCallsFromJSONBytes(raw, skipSearchFnNames)
		}
		var ga geminiGroundingAccumulator
		ga.collectFromResponsesJSON(raw)
		grounding = ga.metadata()
		var response apicompat.ResponsesResponse
		responseBody := raw
		if root := gjson.ParseBytes(raw); root.Get("error").Type == gjson.String && geminiBridgeJSONHasAnswer(root) {
			// Relay notes are not Responses errors and may have a different JSON type.
			responseBody, _ = sjson.DeleteBytes(raw, "error")
		}
		if err := json.Unmarshal(responseBody, &response); err != nil || (response.Status != "completed" && response.Status != "incomplete") {
			return nil, s.writeGoogleError(c, http.StatusBadGateway, "Invalid Gemini upstream response")
		}
		raw, err = json.Marshal(apicompat.ResponsesToChatCompletions(&response, mappedModel))
		if err != nil {
			return nil, err
		}
	}
	if !gjson.GetBytes(raw, "choices").IsArray() || len(gjson.GetBytes(raw, "choices").Array()) == 0 {
		return nil, s.writeGoogleError(c, http.StatusBadGateway, "Empty Gemini upstream response")
	}
	geminiBody := chatCompletionsChoiceToGeminiPayloadWithGrounding(raw, mappedModel, usageMetadata, grounding)
	c.Data(http.StatusOK, "application/json", geminiBody)
	return result, nil
}

func (s *GeminiMessagesCompatService) writeGeminiCountTokensFromBody(c *gin.Context, model string, body []byte) (*ForwardResult, error) {
	text := strings.TrimSpace(gjson.GetBytes(body, "contents").Raw)
	if text == "" {
		text = string(body)
	}
	count := len([]rune(text)) / 4
	if count < 1 {
		count = 1
	}
	payload, _ := json.Marshal(map[string]any{
		"totalTokens": count,
		"model":       model,
	})
	c.Data(http.StatusOK, "application/json", payload)
	return &ForwardResult{Model: model, UpstreamModel: model}, nil
}

func geminiNativeRequestToChatCompletions(model string, body []byte, stream bool) ([]byte, error) {
	return geminiNativeRequestToChatCompletionsWithOptions(model, body, stream, false)
}

func geminiNativeRequestToChatCompletionsWithOptions(model string, body []byte, stream bool, includeHostedWebSearch bool) ([]byte, error) {
	contents := gjson.GetBytes(body, "contents")
	if !contents.IsArray() {
		return nil, fmt.Errorf("missing contents")
	}

	pendingCallIDsByName := make(map[string][]string)
	reservedCallIDs := make(map[string]struct{})
	for _, content := range contents.Array() {
		for _, part := range content.Get("parts").Array() {
			if fc := firstExistingGJSON(part, "functionCall", "function_call"); fc.IsObject() {
				if id := strings.TrimSpace(fc.Get("id").String()); id != "" {
					reservedCallIDs[id] = struct{}{}
				}
			}
			if fr := firstExistingGJSON(part, "functionResponse", "function_response"); fr.IsObject() {
				if id := strings.TrimSpace(fr.Get("id").String()); id != "" {
					reservedCallIDs[id] = struct{}{}
				}
			}
		}
	}
	callSeq := 0
	nextCallID := func() string {
		for {
			callSeq++
			id := fmt.Sprintf("call_%d", callSeq)
			if _, exists := reservedCallIDs[id]; !exists {
				reservedCallIDs[id] = struct{}{}
				return id
			}
		}
	}

	msgs := make([]map[string]any, 0, len(contents.Array())+1)
	for _, content := range contents.Array() {
		role := strings.ToLower(strings.TrimSpace(content.Get("role").String()))
		switch role {
		case "model":
			role = "assistant"
		case "user", "system":
		default:
			role = "user"
		}

		var textParts []string
		var orderedParts []map[string]any
		hasMedia := false
		var toolCalls []map[string]any
		var toolMessages []map[string]any

		for _, part := range content.Get("parts").Array() {
			if part.Get("thought").Bool() {
				continue
			}

			if fc := firstExistingGJSON(part, "functionCall", "function_call"); fc.IsObject() {
				fnName := strings.TrimSpace(fc.Get("name").String())
				if fnName == "" {
					continue
				}
				callID := strings.TrimSpace(fc.Get("id").String())
				if callID == "" {
					callID = nextCallID()
				}
				pendingCallIDsByName[fnName] = append(pendingCallIDsByName[fnName], callID)
				toolCalls = append(toolCalls, map[string]any{
					"id":   callID,
					"type": "function",
					"function": map[string]any{
						"name":      fnName,
						"arguments": serializeGeminiFunctionArgs(fc.Get("args")),
					},
				})
				continue
			}

			if fr := firstExistingGJSON(part, "functionResponse", "function_response"); fr.IsObject() {
				fnName := strings.TrimSpace(fr.Get("name").String())
				callID := resolveGeminiFunctionResponseCallID(fr, fnName, pendingCallIDsByName, nextCallID)
				toolMsg := map[string]any{
					"role":         "tool",
					"tool_call_id": callID,
					"content":      serializeGeminiFunctionResponse(fr),
				}
				if fnName != "" {
					toolMsg["name"] = fnName
				}
				toolMessages = append(toolMessages, toolMsg)
				continue
			}

			if inline := firstExistingGJSON(part, "inlineData", "inline_data"); inline.IsObject() {
				mimeType := strings.TrimSpace(firstNonEmptyGJSONString(inline, "mimeType", "mime_type"))
				data := strings.TrimSpace(inline.Get("data").String())
				if parsedMime, parsedData, ok := parseBase64DataURI(data); ok {
					if mimeType == "" {
						mimeType = parsedMime
					}
					data = parsedData
				}
				if data != "" {
					if mimeType == "" {
						mimeType = detectBase64ImageMIMEType(data, "image/png")
					}
					dataURI := fmt.Sprintf("data:%s;base64,%s", mimeType, data)
					if strings.HasPrefix(strings.ToLower(mimeType), "image/") {
						orderedParts = append(orderedParts, map[string]any{
							"type":      "image_url",
							"image_url": map[string]any{"url": dataURI},
						})
					} else {
						orderedParts = append(orderedParts, map[string]any{
							"type": "file",
							"file": map[string]any{"file_data": dataURI},
						})
					}
					hasMedia = true
				}
				continue
			}

			if fileData := firstExistingGJSON(part, "fileData", "file_data"); fileData.IsObject() {
				mimeType := strings.TrimSpace(firstNonEmptyGJSONString(fileData, "mimeType", "mime_type"))
				fileURI := strings.TrimSpace(firstNonEmptyGJSONString(fileData, "fileUri", "file_uri"))
				lowerURI := strings.ToLower(fileURI)
				if fileURI != "" {
					if parsedMime, parsedData, ok := parseBase64DataURI(fileURI); ok {
						if mimeType == "" {
							mimeType = parsedMime
						}
						dataURI := fmt.Sprintf("data:%s;base64,%s", mimeType, parsedData)
						if strings.HasPrefix(strings.ToLower(mimeType), "image/") {
							orderedParts = append(orderedParts, map[string]any{
								"type":      "image_url",
								"image_url": map[string]any{"url": dataURI},
							})
						} else {
							orderedParts = append(orderedParts, map[string]any{
								"type": "file",
								"file": map[string]any{"file_data": dataURI},
							})
						}
						hasMedia = true
						continue
					}
					if strings.HasPrefix(lowerURI, "https://") || strings.HasPrefix(lowerURI, "http://") {
						if mimeType == "" {
							mimeType = inferImageMIMETypeFromURL(fileURI)
						}
						if mimeType == "" || strings.HasPrefix(strings.ToLower(mimeType), "image/") {
							orderedParts = append(orderedParts, map[string]any{
								"type":      "image_url",
								"image_url": map[string]any{"url": fileURI},
							})
							hasMedia = true
							continue
						}
					}
					return nil, fmt.Errorf("unsupported Gemini fileData reference (mimeType=%q) on OpenAI-compatible upstream; use inlineData or a native Gemini upstream", mimeType)
				}
				continue
			}

			if text := strings.TrimSpace(part.Get("text").String()); text != "" {
				textParts = append(textParts, text)
				orderedParts = append(orderedParts, map[string]any{
					"type": "text",
					"text": text,
				})
			}
		}

		// Tool responses must immediately follow the preceding assistant tool_calls turn.
		if len(toolMessages) > 0 {
			msgs = append(msgs, toolMessages...)
		}

		if len(toolCalls) > 0 {
			assistantMsg := map[string]any{
				"role":       "assistant",
				"tool_calls": toolCalls,
			}
			if hasMedia {
				assistantMsg["content"] = orderedParts
			} else if len(textParts) > 0 {
				assistantMsg["content"] = strings.Join(textParts, "\n")
			}
			msgs = append(msgs, assistantMsg)
			continue
		}

		if hasMedia {
			msgs = append(msgs, map[string]any{"role": role, "content": orderedParts})
		} else if len(textParts) > 0 {
			msgs = append(msgs, map[string]any{"role": role, "content": strings.Join(textParts, "\n")})
		}
	}

	if sys := extractGeminiSystemInstructionText(body); sys != "" {
		msgs = append([]map[string]any{{"role": "system", "content": sys}}, msgs...)
	}
	if len(msgs) == 0 {
		return nil, fmt.Errorf("empty Gemini contents")
	}

	out := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   stream,
	}
	if stream {
		out["stream_options"] = map[string]bool{"include_usage": true}
	}

	if tools, declaredFuncs, hasHostedWebSearch := convertGeminiToolsToChatCompletions(gjson.GetBytes(body, "tools"), includeHostedWebSearch); len(tools) > 0 {
		out["tools"] = tools
		if choice := convertGeminiToolConfigToChatChoice(body, declaredFuncs, hasHostedWebSearch); choice != nil {
			out["tool_choice"] = choice
		}
	}

	if err := applyGeminiGenerationConfigToChatCompletions(body, out); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func firstExistingGJSON(parent gjson.Result, paths ...string) gjson.Result {
	for _, p := range paths {
		if v := parent.Get(p); v.Exists() {
			return v
		}
	}
	return gjson.Result{}
}

func firstNonEmptyGJSONString(parent gjson.Result, paths ...string) string {
	for _, p := range paths {
		if s := strings.TrimSpace(parent.Get(p).String()); s != "" {
			return s
		}
	}
	return ""
}

func extractGeminiSystemInstructionText(body []byte) string {
	sys := gjson.GetBytes(body, "systemInstruction")
	if !sys.Exists() {
		sys = gjson.GetBytes(body, "system_instruction")
	}
	if !sys.Exists() {
		return ""
	}
	if sys.Type == gjson.String {
		return strings.TrimSpace(sys.String())
	}
	var parts []string
	for _, part := range sys.Get("parts").Array() {
		if text := strings.TrimSpace(part.Get("text").String()); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func serializeGeminiFunctionArgs(args gjson.Result) string {
	if !args.Exists() || args.Type == gjson.Null {
		return "{}"
	}
	if args.Type == gjson.String {
		trimmed := strings.TrimSpace(args.String())
		if trimmed == "" {
			return "{}"
		}
		return trimmed
	}
	raw := strings.TrimSpace(args.Raw)
	if raw == "" {
		return "{}"
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, []byte(raw)); err == nil {
		return compacted.String()
	}
	return raw
}

func resolveGeminiFunctionResponseCallID(
	fr gjson.Result,
	fnName string,
	pendingByName map[string][]string,
	nextCallID func() string,
) string {
	if explicit := strings.TrimSpace(fr.Get("id").String()); explicit != "" {
		if queue := pendingByName[fnName]; len(queue) > 0 {
			for i, candidate := range queue {
				if candidate == explicit {
					pendingByName[fnName] = append(queue[:i], queue[i+1:]...)
					break
				}
			}
		}
		return explicit
	}
	if queue := pendingByName[fnName]; len(queue) > 0 {
		id := queue[0]
		pendingByName[fnName] = queue[1:]
		return id
	}
	return nextCallID()
}

func serializeGeminiFunctionResponse(fr gjson.Result) string {
	resp := fr.Get("response")
	if resp.Exists() && resp.Type != gjson.Null {
		if resp.Type == gjson.String {
			return resp.String()
		}
		raw := strings.TrimSpace(resp.Raw)
		if raw != "" {
			var compacted bytes.Buffer
			if err := json.Compact(&compacted, []byte(raw)); err == nil {
				return compacted.String()
			}
			return raw
		}
	}
	var textParts []string
	for _, p := range fr.Get("parts").Array() {
		if text := strings.TrimSpace(p.Get("text").String()); text != "" {
			textParts = append(textParts, text)
		}
	}
	if len(textParts) > 0 {
		return strings.Join(textParts, "\n")
	}
	return "{}"
}

func convertGeminiToolsToChatCompletions(tools gjson.Result, includeHostedWebSearch bool) ([]map[string]any, []string, bool) {
	if !tools.IsArray() {
		return nil, nil, false
	}
	out := make([]map[string]any, 0)
	declaredFuncs := make([]string, 0)
	seenFuncs := make(map[string]struct{})
	recordFunc := func(name string) {
		if _, exists := seenFuncs[name]; !exists {
			seenFuncs[name] = struct{}{}
			declaredFuncs = append(declaredFuncs, name)
		}
	}
	seenWebSearch := false
	for _, entry := range tools.Array() {
		if decls := firstExistingGJSON(entry, "functionDeclarations", "function_declarations"); decls.IsArray() {
			for _, decl := range decls.Array() {
				name := strings.TrimSpace(decl.Get("name").String())
				if name == "" {
					continue
				}
				fn := map[string]any{"name": name}
				if desc := strings.TrimSpace(decl.Get("description").String()); desc != "" {
					fn["description"] = desc
				}
				if schema := firstExistingGJSON(decl, "parametersJsonSchema", "parameters_json_schema"); schema.IsObject() {
					if normalized := normalizeGeminiSchemaToOpenAIJSONSchema(schema.Raw, true, false); normalized != nil {
						fn["parameters"] = normalized
					}
				} else if schema := decl.Get("parameters"); schema.IsObject() {
					if normalized := normalizeGeminiSchemaToOpenAIJSONSchema(schema.Raw, true, true); normalized != nil {
						fn["parameters"] = normalized
					}
				}
				recordFunc(name)
				out = append(out, map[string]any{
					"type":     "function",
					"function": fn,
				})
			}
		}

		// Pass through already-formatted OpenAI function tool entries if provided.
		if strings.EqualFold(strings.TrimSpace(entry.Get("type").String()), "function") && entry.Get("function").IsObject() {
			fnObj := entry.Get("function")
			if name := strings.TrimSpace(fnObj.Get("name").String()); name != "" {
				fn := map[string]any{"name": name}
				if desc := strings.TrimSpace(fnObj.Get("description").String()); desc != "" {
					fn["description"] = desc
				}
				if params := fnObj.Get("parameters"); params.IsObject() {
					if normalized := normalizeGeminiSchemaToOpenAIJSONSchema(params.Raw, true, false); normalized != nil {
						fn["parameters"] = normalized
					}
				}
				recordFunc(name)
				out = append(out, map[string]any{
					"type":     "function",
					"function": fn,
				})
			}
		}

		// On OpenAI /v1/responses, googleSearch maps cleanly to the hosted web_search tool.
		// Gemini codeExecution is intentionally omitted here because OpenAI Responses requires
		// code_interpreter + an explicit container configuration rather than a bare code_execution type.
		if includeHostedWebSearch && !seenWebSearch &&
			firstExistingGJSON(entry, "googleSearch", "google_search", "googleSearchRetrieval", "google_search_retrieval").Exists() {
			seenWebSearch = true
			out = append(out, map[string]any{"type": "web_search"})
		}
	}
	return out, declaredFuncs, seenWebSearch
}

func convertGeminiToolConfigToChatChoice(body []byte, declaredFuncs []string, hasHostedWebSearch bool) any {
	tc := gjson.GetBytes(body, "toolConfig")
	if !tc.Exists() {
		tc = gjson.GetBytes(body, "tool_config")
	}
	if !tc.IsObject() {
		return nil
	}
	fcc := firstExistingGJSON(tc, "functionCallingConfig", "function_calling_config")
	if !fcc.IsObject() {
		return nil
	}
	mode := strings.ToUpper(strings.TrimSpace(fcc.Get("mode").String()))
	var allowedNames []string
	if names := firstExistingGJSON(fcc, "allowedFunctionNames", "allowed_function_names"); names.IsArray() {
		for _, n := range names.Array() {
			if s := strings.TrimSpace(n.String()); s != "" {
				allowedNames = append(allowedNames, s)
			}
		}
	}

	buildAllowedTools := func(fnNames []string, allowedMode string, includeWebSearch bool) map[string]any {
		extra := 0
		if includeWebSearch {
			extra = 1
		}
		allowed := make([]map[string]any, 0, len(fnNames)+extra)
		for _, name := range fnNames {
			allowed = append(allowed, map[string]any{
				"type":     "function",
				"function": map[string]any{"name": name},
			})
		}
		if includeWebSearch {
			allowed = append(allowed, map[string]any{"type": "web_search"})
		}
		return map[string]any{
			"type": "allowed_tools",
			"allowed_tools": map[string]any{
				"mode":  allowedMode,
				"tools": allowed,
			},
		}
	}

	switch mode {
	case "NONE":
		if hasHostedWebSearch {
			// Gemini functionCallingConfig.mode=NONE disables function calling, not googleSearch.
			if len(declaredFuncs) > 0 {
				return buildAllowedTools(nil, "auto", true)
			}
			return nil
		}
		return "none"
	case "ANY":
		targets := allowedNames
		if len(targets) == 0 && hasHostedWebSearch {
			// Require one of the declared functions rather than allowing hosted search alone to satisfy ANY.
			targets = declaredFuncs
		}
		if len(targets) == 1 {
			return map[string]any{
				"type":     "function",
				"function": map[string]any{"name": targets[0]},
			}
		}
		if len(targets) > 1 {
			return buildAllowedTools(targets, "required", false)
		}
		if hasHostedWebSearch {
			return nil
		}
		return "required"
	case "AUTO", "VALIDATED":
		// VALIDATED permits normal text responses as well as schema-validated calls to allowed functions.
		if len(allowedNames) > 0 {
			return buildAllowedTools(allowedNames, "auto", hasHostedWebSearch)
		}
		return "auto"
	default:
		if len(allowedNames) > 0 {
			return buildAllowedTools(allowedNames, "auto", hasHostedWebSearch)
		}
		return nil
	}
}

func normalizeGeminiSchemaToOpenAIJSONSchema(raw string, isRoot bool, isGeminiProtoSchema bool) map[string]any {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var schema map[string]any
	if err := dec.Decode(&schema); err != nil || schema == nil {
		return nil
	}
	normalizeGeminiSchemaMap(schema, isGeminiProtoSchema)
	if isRoot {
		if _, hasType := schema["type"]; !hasType {
			if _, hasProps := schema["properties"]; hasProps {
				schema["type"] = "object"
			}
		}
	}
	return schema
}

func normalizeGeminiSchemaTypeString(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "OBJECT":
		return "object", true
	case "STRING":
		return "string", true
	case "NUMBER":
		return "number", true
	case "INTEGER":
		return "integer", true
	case "BOOLEAN":
		return "boolean", true
	case "ARRAY":
		return "array", true
	case "NULL":
		return "null", true
	case "TYPE_UNSPECIFIED", "":
		return "", false
	default:
		return raw, true
	}
}

func normalizeGeminiSchemaMap(m map[string]any, isGeminiProtoSchema bool) {
	if rawType, ok := m["type"].(string); ok {
		if norm, keep := normalizeGeminiSchemaTypeString(rawType); keep {
			m["type"] = norm
		} else {
			delete(m, "type")
		}
	} else if typeArr, ok := m["type"].([]any); ok {
		normalized := make([]any, 0, len(typeArr))
		for _, elem := range typeArr {
			if s, ok := elem.(string); ok {
				if norm, keep := normalizeGeminiSchemaTypeString(s); keep {
					normalized = append(normalized, norm)
				}
			} else {
				normalized = append(normalized, elem)
			}
		}
		if len(normalized) > 0 {
			m["type"] = normalized
		} else {
			delete(m, "type")
		}
	}

	if isGeminiProtoSchema {
		for _, boundKey := range []string{"minItems", "maxItems", "minLength", "maxLength", "minProperties", "maxProperties"} {
			if rawBound, ok := m[boundKey].(string); ok {
				if parsed, err := strconv.ParseInt(strings.TrimSpace(rawBound), 10, 64); err == nil && parsed >= 0 {
					m[boundKey] = parsed
				}
			}
		}
	}

	nullable, _ := m["nullable"].(bool)
	delete(m, "nullable")

	for _, mapKey := range []string{"properties", "$defs", "definitions"} {
		if childMap, ok := m[mapKey].(map[string]any); ok {
			for _, v := range childMap {
				if sub, ok := v.(map[string]any); ok {
					normalizeGeminiSchemaMap(sub, isGeminiProtoSchema)
				}
			}
		}
	}
	if itemsObj, ok := m["items"].(map[string]any); ok {
		normalizeGeminiSchemaMap(itemsObj, isGeminiProtoSchema)
	} else if itemsArr, ok := m["items"].([]any); ok {
		for _, elem := range itemsArr {
			if sub, ok := elem.(map[string]any); ok {
				normalizeGeminiSchemaMap(sub, isGeminiProtoSchema)
			}
		}
	}
	if addProps, ok := m["additionalProperties"].(map[string]any); ok {
		normalizeGeminiSchemaMap(addProps, isGeminiProtoSchema)
	}
	for _, listKey := range []string{"anyOf", "oneOf", "allOf", "prefixItems"} {
		if arr, ok := m[listKey].([]any); ok {
			for _, elem := range arr {
				if sub, ok := elem.(map[string]any); ok {
					normalizeGeminiSchemaMap(sub, isGeminiProtoSchema)
				}
			}
		}
	}

	if nullable {
		applyNullabilityToJSONSchema(m)
	}
}

func applyNullabilityToJSONSchema(m map[string]any) {
	if t, ok := m["type"].(string); ok && t != "" {
		if t != "null" {
			m["type"] = []any{t, "null"}
		}
		return
	}
	if types, ok := m["type"].([]any); ok {
		for _, elem := range types {
			if s, ok := elem.(string); ok && s == "null" {
				return
			}
		}
		m["type"] = append(types, "null")
		return
	}
	for _, listKey := range []string{"anyOf", "oneOf"} {
		if branches, ok := m[listKey].([]any); ok {
			for _, elem := range branches {
				if sub, ok := elem.(map[string]any); ok && sub["type"] == "null" {
					return
				}
			}
			m[listKey] = append(branches, map[string]any{"type": "null"})
			return
		}
	}
}

func parseGeminiProtoInt64(v gjson.Result) (int64, bool) {
	switch v.Type {
	case gjson.Number:
		raw := strings.TrimSpace(v.Raw)
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return parsed, true
		}
		f := v.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f {
			return int64(f), true
		}
		return 0, false
	case gjson.String:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v.String()), 10, 64)
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func applyGeminiGenerationConfigToChatCompletions(body []byte, out map[string]any) error {
	camelCfg := gjson.GetBytes(body, "generationConfig")
	snakeCfg := gjson.GetBytes(body, "generation_config")
	if !camelCfg.IsObject() && !snakeCfg.IsObject() {
		return nil
	}
	getCfg := func(camelKey, snakeKey string) gjson.Result {
		for _, container := range []gjson.Result{camelCfg, snakeCfg} {
			if !container.IsObject() {
				continue
			}
			if v := container.Get(camelKey); v.Exists() {
				return v
			}
			if snakeKey != camelKey {
				if v := container.Get(snakeKey); v.Exists() {
					return v
				}
			}
		}
		return gjson.Result{}
	}

	if n := getCfg("candidateCount", "candidate_count"); n.Exists() {
		if count, ok := parseGeminiProtoInt64(n); ok && count > 1 {
			return fmt.Errorf("candidateCount > 1 is not supported on OpenAI-compatible upstream")
		}
	}

	if temp := getCfg("temperature", "temperature"); temp.Exists() && temp.Type == gjson.Number {
		out["temperature"] = temp.Value()
	}
	if topP := getCfg("topP", "top_p"); topP.Exists() && topP.Type == gjson.Number {
		out["top_p"] = topP.Value()
	}
	if maxTok := getCfg("maxOutputTokens", "max_output_tokens"); maxTok.Exists() {
		if maxTok.Type == gjson.Number {
			out["max_tokens"] = maxTok.Value()
		} else if parsed, ok := parseGeminiProtoInt64(maxTok); ok {
			out["max_tokens"] = parsed
		}
	}
	if stops := getCfg("stopSequences", "stop_sequences"); stops.IsArray() {
		stopList := make([]string, 0, len(stops.Array()))
		for _, s := range stops.Array() {
			if s.Type == gjson.String && s.String() != "" {
				stopList = append(stopList, s.String())
			}
		}
		if len(stopList) > 0 {
			out["stop"] = stopList
		}
	}
	if pp := getCfg("presencePenalty", "presence_penalty"); pp.Exists() && pp.Type == gjson.Number {
		out["presence_penalty"] = pp.Value()
	}
	if fp := getCfg("frequencyPenalty", "frequency_penalty"); fp.Exists() && fp.Type == gjson.Number {
		out["frequency_penalty"] = fp.Value()
	}
	if seed := getCfg("seed", "seed"); seed.Exists() {
		if parsed, ok := parseGeminiProtoInt64(seed); ok {
			out["seed"] = parsed
		}
	}

	responseMime := strings.ToLower(strings.TrimSpace(getCfg("responseMimeType", "response_mime_type").String()))
	responseSchema := getCfg("responseJsonSchema", "response_json_schema")
	isGeminiProtoSchema := false
	if !responseSchema.IsObject() {
		responseSchema = getCfg("responseSchema", "response_schema")
		isGeminiProtoSchema = responseSchema.IsObject()
	}
	if responseMime == "application/json" || responseSchema.IsObject() {
		if responseSchema.IsObject() {
			if normalized := normalizeGeminiSchemaToOpenAIJSONSchema(responseSchema.Raw, true, isGeminiProtoSchema); normalized != nil {
				out["response_format"] = map[string]any{
					"type": "json_schema",
					"json_schema": map[string]any{
						"name":   "response",
						"schema": normalized,
					},
				}
			} else {
				out["response_format"] = map[string]any{"type": "json_object"}
			}
		} else {
			out["response_format"] = map[string]any{"type": "json_object"}
		}
	}
	return nil
}

func chatCompletionsToGeminiNative(raw []byte, model string) ([]byte, ClaudeUsage) {
	usage, _ := extractOpenAIUsageFromJSONBytes(raw)
	metadata := geminiBridgeUsageMetadata(usage, geminiBridgeUsageObject(raw))
	return chatCompletionsChoiceToGeminiPayload(raw, model, metadata), geminiBridgeClaudeUsage(usage)
}

func chatCompletionsChoiceToGeminiPayload(raw []byte, model string, metadata map[string]any) []byte {
	return chatCompletionsChoiceToGeminiPayloadWithGrounding(raw, model, metadata, nil)
}

func chatCompletionsChoiceToGeminiPayloadWithGrounding(raw []byte, model string, metadata map[string]any, grounding map[string]any) []byte {
	choice := gjson.GetBytes(raw, "choices.0")
	msg := choice.Get("message")
	finish := geminiBridgeFinishReason(choice.Get("finish_reason").String())
	parts := extractGeminiPartsFromChatMessage(msg, finish)
	return geminiBridgePartsPayloadWithGrounding(parts, model, finish, metadata, grounding)
}

func extractGeminiPartsFromChatMessage(msg gjson.Result, finish string) []map[string]any {
	parts := make([]map[string]any, 0, 2)
	dropTruncatedTools := finish == "MAX_TOKENS"

	reasoning := msg.Get("reasoning_content").String()
	if reasoning == "" {
		reasoning = msg.Get("reasoning").String()
	}
	if reasoning != "" {
		parts = append(parts, map[string]any{
			"text":    reasoning,
			"thought": true,
		})
	}

	content := msg.Get("content")
	switch {
	case content.Type == gjson.String && content.String() != "":
		parts = append(parts, map[string]any{"text": content.String()})
	case content.IsArray():
		for _, item := range content.Array() {
			typ := strings.ToLower(strings.TrimSpace(item.Get("type").String()))
			switch typ {
			case "text", "output_text", "":
				if t := item.Get("text").String(); t != "" {
					parts = append(parts, map[string]any{"text": t})
				}
			case "image_url", "input_image":
				if rawURL := extractOpenAIChatImageRef(item); rawURL != "" {
					if part := geminiPartFromImageRef(rawURL); part != nil {
						parts = append(parts, part)
					}
				}
			}
		}
	}

	if msgImages := msg.Get("images"); msgImages.IsArray() {
		for _, item := range msgImages.Array() {
			if rawURL := extractOpenAIChatImageRef(item); rawURL != "" {
				if part := geminiPartFromImageRef(rawURL); part != nil {
					parts = append(parts, part)
				}
			}
		}
	}

	toolCalls := msg.Get("tool_calls")
	if toolCalls.IsArray() && len(toolCalls.Array()) > 0 {
		for _, tc := range toolCalls.Array() {
			fnName := strings.TrimSpace(tc.Get("function.name").String())
			if fnName == "" {
				continue
			}
			args, complete := parseGeminiToolCallArgs(tc.Get("function.arguments"))
			if dropTruncatedTools && !complete {
				continue
			}
			fc := map[string]any{
				"name": fnName,
				"args": args,
			}
			if id := strings.TrimSpace(tc.Get("id").String()); id != "" {
				fc["id"] = id
			}
			parts = append(parts, map[string]any{"functionCall": fc})
		}
	} else if legacyFC := msg.Get("function_call"); legacyFC.IsObject() {
		if fnName := strings.TrimSpace(legacyFC.Get("name").String()); fnName != "" {
			args, complete := parseGeminiToolCallArgs(legacyFC.Get("arguments"))
			if !dropTruncatedTools || complete {
				parts = append(parts, map[string]any{
					"functionCall": map[string]any{
						"name": fnName,
						"args": args,
					},
				})
			}
		}
	}

	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	return parts
}

func extractOpenAIChatImageRef(item gjson.Result) string {
	if !item.Exists() || item.Type == gjson.Null {
		return ""
	}
	if item.Type == gjson.String {
		return strings.TrimSpace(item.String())
	}
	if !item.IsObject() {
		return ""
	}
	if imgURL := item.Get("image_url"); imgURL.Exists() && imgURL.Type != gjson.Null {
		switch {
		case imgURL.Type == gjson.String:
			if v := strings.TrimSpace(imgURL.String()); v != "" {
				return v
			}
		case imgURL.IsObject():
			if v := strings.TrimSpace(imgURL.Get("url").String()); v != "" {
				return v
			}
		}
	}
	if urlVal := item.Get("url"); urlVal.Type == gjson.String {
		return strings.TrimSpace(urlVal.String())
	}
	return ""
}

func geminiPartFromImageRef(rawURL string) map[string]any {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	if mime, b64, ok := parseBase64DataURI(rawURL); ok {
		return map[string]any{
			"inlineData": map[string]any{
				"mimeType": mime,
				"data":     b64,
			},
		}
	}
	lower := strings.ToLower(rawURL)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		fd := map[string]any{"fileUri": rawURL}
		if inferred := inferImageMIMETypeFromURL(rawURL); inferred != "" {
			fd["mimeType"] = inferred
		}
		return map[string]any{"fileData": fd}
	}
	return nil
}

func parseBase64DataURI(raw string) (mimeType string, data string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < len("data:") || !strings.EqualFold(trimmed[:len("data:")], "data:") {
		return "", "", false
	}
	rest := trimmed[len("data:"):]
	lowerRest := strings.ToLower(rest)
	semi := strings.Index(lowerRest, ";base64,")
	if semi <= 0 {
		return "", "", false
	}
	mimeType = strings.TrimSpace(rest[:semi])
	data = strings.TrimSpace(rest[semi+len(";base64,"):])
	if mimeType == "" || data == "" {
		return "", "", false
	}
	return mimeType, data, true
}

func decodeJSONObjectUseNumber(raw string) (map[string]any, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return obj, true
}

func decodeJSONAnyUseNumber(raw string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return val, true
}

func parseGeminiToolCallArgs(raw gjson.Result) (map[string]any, bool) {
	if !raw.Exists() || raw.Type == gjson.Null {
		return map[string]any{}, true
	}
	if raw.IsObject() {
		if obj, ok := decodeJSONObjectUseNumber(raw.Raw); ok {
			return obj, true
		}
		return map[string]any{}, false
	}
	if raw.Type == gjson.String {
		return parseGeminiToolCallArgsString(raw.String())
	}
	if val, ok := decodeJSONAnyUseNumber(raw.Raw); ok {
		return map[string]any{"value": val}, false
	}
	return map[string]any{"raw": raw.Raw}, false
}

func parseGeminiToolCallArgsString(s string) (map[string]any, bool) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return map[string]any{}, true
	}
	if obj, ok := decodeJSONObjectUseNumber(trimmed); ok {
		return obj, true
	}
	if anyVal, ok := decodeJSONAnyUseNumber(trimmed); ok {
		if anyVal == nil {
			return map[string]any{}, true
		}
		return map[string]any{"value": anyVal}, false
	}
	return map[string]any{"raw": trimmed}, false
}

func geminiBridgeClaudeUsage(usage OpenAIUsage) ClaudeUsage {
	return ClaudeUsage{
		InputTokens:  max(usage.InputTokens-usage.CacheReadInputTokens-usage.CacheCreationInputTokens, 0),
		OutputTokens: usage.OutputTokens, CacheReadInputTokens: usage.CacheReadInputTokens,
		CacheCreationInputTokens: usage.CacheCreationInputTokens, ImageOutputTokens: usage.ImageOutputTokens,
	}
}

func geminiBridgeUsageObject(raw []byte) gjson.Result {
	if usage := gjson.GetBytes(raw, "response.usage"); usage.IsObject() {
		return usage
	}
	return gjson.GetBytes(raw, "usage")
}

func geminiBridgeUsageMetadata(usage OpenAIUsage, raw gjson.Result) map[string]any {
	thoughts := max(int(firstPositiveGJSONInt(raw.Get("completion_tokens_details.reasoning_tokens"), raw.Get("output_tokens_details.reasoning_tokens"))), 0)
	metadata := map[string]any{
		"promptTokenCount":        usage.InputTokens,
		"candidatesTokenCount":    max(usage.OutputTokens-thoughts, 0),
		"totalTokenCount":         usage.InputTokens + usage.OutputTokens,
		"cachedContentTokenCount": usage.CacheReadInputTokens,
	}
	if thoughts > 0 {
		metadata["thoughtsTokenCount"] = thoughts
	}
	return metadata
}

func geminiBridgeFinishReason(finish string) string {
	switch finish {
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func geminiBridgePayload(text, model, finish string, metadata map[string]any) []byte {
	return geminiBridgePartsPayload([]map[string]any{{"text": text}}, model, finish, metadata)
}

func geminiBridgePartsPayload(parts []map[string]any, model, finish string, metadata map[string]any) []byte {
	return geminiBridgePartsPayloadWithGrounding(parts, model, finish, metadata, nil)
}

func geminiBridgePartsPayloadWithGrounding(parts []map[string]any, model, finish string, metadata map[string]any, grounding map[string]any) []byte {
	if len(parts) == 0 {
		parts = []map[string]any{{"text": ""}}
	}
	candidate := map[string]any{
		"content": map[string]any{"role": "model", "parts": parts},
	}
	if finish != "" {
		candidate["finishReason"] = finish
	}
	if len(grounding) > 0 {
		candidate["groundingMetadata"] = grounding
	}
	payload := map[string]any{
		"candidates": []map[string]any{
			candidate,
		},
		"modelVersion": model,
	}
	if metadata != nil {
		payload["usageMetadata"] = metadata
	}
	data, _ := json.Marshal(payload)
	return data
}

type geminiGroundingAccumulator struct {
	chunks     []map[string]any
	uriToIndex map[string]int
	queries    []string
	seenQuery  map[string]struct{}
}

func (g *geminiGroundingAccumulator) addCitation(uri, title string) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return
	}
	title = strings.TrimSpace(title)
	if g.uriToIndex == nil {
		g.uriToIndex = make(map[string]int)
	}
	if idx, exists := g.uriToIndex[uri]; exists {
		if title != "" {
			if web, ok := g.chunks[idx]["web"].(map[string]any); ok {
				if existingTitle, _ := web["title"].(string); existingTitle == "" {
					web["title"] = title
				}
			}
		}
		return
	}
	web := map[string]any{"uri": uri}
	if title != "" {
		web["title"] = title
	}
	g.uriToIndex[uri] = len(g.chunks)
	g.chunks = append(g.chunks, map[string]any{"web": web})
}

func (g *geminiGroundingAccumulator) addQuery(query string) {
	query = strings.TrimSpace(query)
	if query == "" {
		return
	}
	if g.seenQuery == nil {
		g.seenQuery = make(map[string]struct{})
	}
	if _, exists := g.seenQuery[query]; exists {
		return
	}
	g.seenQuery[query] = struct{}{}
	g.queries = append(g.queries, query)
}

func (g *geminiGroundingAccumulator) collectFromAnnotation(ann gjson.Result) {
	if !ann.IsObject() {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(ann.Get("type").String()), "url_citation") {
		return
	}
	uri := strings.TrimSpace(ann.Get("url").String())
	title := strings.TrimSpace(ann.Get("title").String())
	if uri == "" {
		uri = strings.TrimSpace(ann.Get("url_citation.url").String())
		if title == "" {
			title = strings.TrimSpace(ann.Get("url_citation.title").String())
		}
	}
	g.addCitation(uri, title)
}

func (g *geminiGroundingAccumulator) collectFromOutputItem(item gjson.Result) {
	if !item.IsObject() {
		return
	}
	switch strings.ToLower(strings.TrimSpace(item.Get("type").String())) {
	case "web_search_call", "web_search_preview_call":
		g.addQuery(item.Get("action.query").String())
		for _, q := range item.Get("action.queries").Array() {
			g.addQuery(q.String())
		}
	case "message":
		for _, part := range item.Get("content").Array() {
			for _, ann := range part.Get("annotations").Array() {
				g.collectFromAnnotation(ann)
			}
		}
	}
}

func (g *geminiGroundingAccumulator) collectFromOutputArray(arr gjson.Result) {
	if !arr.IsArray() {
		return
	}
	for _, item := range arr.Array() {
		g.collectFromOutputItem(item)
	}
}

func (g *geminiGroundingAccumulator) collectFromResponsesJSON(raw []byte) {
	if nested := gjson.GetBytes(raw, "response.output"); nested.IsArray() {
		g.collectFromOutputArray(nested)
		return
	}
	g.collectFromOutputArray(gjson.GetBytes(raw, "output"))
}

func (g *geminiGroundingAccumulator) collectFromResponsesSSEFrame(parsed openAISSEDataFrame) {
	switch parsed.eventType {
	case "response.output_text.annotation.added":
		g.collectFromAnnotation(parsed.root.Get("annotation"))
	case "response.content_part.done":
		for _, ann := range parsed.root.Get("part.annotations").Array() {
			g.collectFromAnnotation(ann)
		}
	case "response.output_item.done":
		g.collectFromOutputItem(parsed.root.Get("item"))
	case "response.completed", "response.done", "response.incomplete":
		g.collectFromOutputArray(parsed.root.Get("response.output"))
	}
}

func (g *geminiGroundingAccumulator) metadata() map[string]any {
	if len(g.chunks) == 0 && len(g.queries) == 0 {
		return nil
	}
	m := make(map[string]any, 2)
	if len(g.chunks) > 0 {
		m["groundingChunks"] = g.chunks
	}
	if len(g.queries) > 0 {
		m["webSearchQueries"] = g.queries
	}
	return m
}

type geminiStreamToolCallAccumulator struct {
	id   string
	name string
	args strings.Builder
}

func (s *GeminiMessagesCompatService) streamKeepaliveInterval() time.Duration {
	if s == nil || s.cfg == nil || s.cfg.Gateway.StreamKeepaliveInterval <= 0 {
		return 0
	}
	return time.Duration(s.cfg.Gateway.StreamKeepaliveInterval) * time.Second
}

func isGeminiBridgeUpstreamSSEResponse(resp *http.Response) bool {
	if resp == nil || resp.StatusCode != http.StatusOK {
		return false
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	return ct == "" || strings.Contains(strings.ToLower(ct), "text/event-stream")
}

func (s *GeminiMessagesCompatService) pipeOpenAIStreamAsGemini(
	ctx context.Context,
	c *gin.Context,
	body io.Reader,
	model, protocol string,
	start time.Time,
	countHostedSearch bool,
	skipSearchFnNames map[string]struct{},
	keepaliveInterval time.Duration,
) (*ForwardResult, int, bool, error) {
	result := &ForwardResult{Model: model, UpstreamModel: model, Stream: true}
	var meter geminiOutputMeter
	hasFinalOutput := false
	streamBalanceGuard, _ := BalancePreauthorizationGuardFromContext(ctx)
	ArmOpenAIStreamSSEKeepalive(c)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var parser openAICompatSSEFrameParser
	state := apicompat.NewResponsesEventToChatState()
	state.Model = model
	var metadata map[string]any
	var grounding geminiGroundingAccumulator
	seenSearchCalls := make(map[string]struct{})
	var streamErr error
	streamStatus := http.StatusBadGateway
	financialFailure := false
	policyFailure := false
	streamMessage := "Gemini upstream stream did not complete"
	finish := ""
	terminal := false
	toolCalls := make([]*geminiStreamToolCallAccumulator, 0)
	explicitIndexToSlot := make(map[int]int)
	idToSlot := make(map[string]int)
	lastUnindexedSlot := -1
	lastClientWriteAt := time.Now()
	recordFirstToken := func() {
		if result.FirstTokenMs == nil {
			ms := int(time.Since(start).Milliseconds())
			result.FirstTokenMs = &ms
		}
	}
	var framer geminiNativeSSEFramer
	write := func(data []byte) error {
		if result.ClientDisconnect {
			return io.ErrClosedPipe
		}
		if err := ctx.Err(); err != nil {
			result.ClientDisconnect = true
			return err
		}
		MarkResponseCommitted(c)
		framer.ObserveTerminal(data, false)
		if _, err := c.Writer.Write(framer.FrameDataTerminated(data)); err != nil {
			result.ClientDisconnect = true
			return err
		}
		c.Writer.Flush()
		lastClientWriteAt = time.Now()
		return nil
	}
	writeKeepalive := func() error {
		if result.ClientDisconnect {
			return io.ErrClosedPipe
		}
		if err := ctx.Err(); err != nil {
			result.ClientDisconnect = true
			return err
		}
		if framer.SuppressKeepalive() {
			return nil
		}
		MarkResponseCommitted(c)
		if _, err := c.Writer.Write(geminiNativeSSEKeepaliveBytes); err != nil {
			result.ClientDisconnect = true
			return err
		}
		c.Writer.Flush()
		lastClientWriteAt = time.Now()
		return nil
	}
	consume := func(frame openAICompatSSEFrame, ok bool) {
		if !ok || terminal || result.ClientDisconnect || ctx.Err() != nil {
			return
		}
		parsed := parseOpenAISSEDataFrame([]byte(frame.Data), frame.EventType)
		if parsed.isDone() {
			if protocol == APIProtocolChatCompletions && finish != "" {
				terminal = true
			}
			return
		}
		if !parsed.validJSON {
			streamErr = errors.New("invalid Gemini upstream stream event")
			terminal = true
			return
		}
		if usage, ok := openAIUsageFromGJSON(geminiBridgeUsageObject(parsed.data)); ok {
			result.Usage = geminiBridgeClaudeUsage(usage)
			metadata = geminiBridgeUsageMetadata(usage, geminiBridgeUsageObject(parsed.data))
			if protocol == APIProtocolChatCompletions && finish != "" && result.Usage.OutputTokens > 0 {
				hasFinalOutput = true
			}
		}
		failureEventType := parsed.eventType
		if frame.EventType == "error" || frame.EventType == "response.failed" {
			// A payload type must not hide an explicit SSE error event.
			failureEventType = frame.EventType
		}
		if status, explicitError := geminiBridgeFailureStatus(parsed.data, failureEventType, parsed.root, true); status != 0 {
			policyFailure = policyFailure || !geminiBridgeNonBillableFailure(parsed.data)
			result.PolicyRefusalBilled = policyFailure
			result.NonBillableUpstreamError = !policyFailure && (result.NonBillableUpstreamError || explicitError)
			streamStatus = status
			financialFailure = financialFailure || IsUpstreamFinancialError(status, parsed.data)
			streamErr = fmt.Errorf("gemini upstream stream failed: %s", failureEventType)
			// Error preludes in either protocol may be followed by a successful finish.
			// Keep the pending failure until that finish or EOF; never turn [DONE] alone into success.
			terminal = failureEventType != "error" && failureEventType != ""
			return
		}
		// A pending provider prelude must not discard later answer deltas.
		if protocol == APIProtocolResponses {
			if countHostedSearch {
				result.SearchCount += countNativeSearchCallsInSSEFrameDedup(parsed, seenSearchCalls, skipSearchFnNames)
			}
			grounding.collectFromResponsesSSEFrame(parsed)
		}
		var chunks []apicompat.ChatCompletionsChunk
		successfulChatFinish := false
		if protocol == APIProtocolResponses {
			var event apicompat.ResponsesStreamEvent
			if err := json.Unmarshal(parsed.data, &event); err != nil {
				streamErr = err
				terminal = true
				return
			}
			event.Type = parsed.eventType
			chunks = apicompat.ResponsesEventToChatChunks(&event, state)
			terminal = isOpenAICompatResponsesTerminalEvent(event.Type)
			if terminal && result.Usage.OutputTokens > 0 {
				hasFinalOutput = true
			}
		} else {
			var chunk apicompat.ChatCompletionsChunk
			if err := json.Unmarshal(parsed.data, &chunk); err != nil {
				streamErr = err
				terminal = true
				return
			}
			chunks = []apicompat.ChatCompletionsChunk{chunk}
		}
		abortTopUp := func(topUpErr error) {
			result.NonBillableUpstreamError = false
			financialFailure = false
			streamErr = wrapStreamOutputHoldTopUpFailure(topUpErr)
			streamStatus = http.StatusServiceUnavailable
			if errors.Is(topUpErr, ErrBalanceWithholdingFailed) {
				streamStatus = http.StatusTooManyRequests
			}
			streamMessage = "Streaming output balance reservation failed"
			terminal = true
		}
		for _, chunk := range chunks {
			for _, choice := range chunk.Choices {
				if choice.Index != 0 {
					continue
				}
				var reasoningText string
				switch {
				case choice.Delta.ReasoningContent != nil && *choice.Delta.ReasoningContent != "":
					reasoningText = *choice.Delta.ReasoningContent
				case choice.Delta.Reasoning != nil && *choice.Delta.Reasoning != "":
					reasoningText = *choice.Delta.Reasoning
				}
				if reasoningText != "" {
					if err := ctx.Err(); err != nil {
						result.ClientDisconnect = true
						streamErr = err
						terminal = true
						return
					}
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(ctx, len(reasoningText)); topUpErr != nil {
						abortTopUp(topUpErr)
						return
					}
					meter.addText(reasoningText)
					recordFirstToken()
					if err := write(geminiBridgePartsPayload([]map[string]any{{"text": reasoningText, "thought": true}}, model, "", nil)); err != nil {
						streamErr = err
						terminal = true
						return
					}
				}
				if len(choice.Delta.ToolCalls) > 0 {
					if err := ctx.Err(); err != nil {
						result.ClientDisconnect = true
						streamErr = err
						terminal = true
						return
					}
					toolBytes := 0
					for _, tc := range choice.Delta.ToolCalls {
						toolBytes += len(tc.Function.Name) + len(tc.Function.Arguments)
					}
					if toolBytes > 0 {
						if topUpErr := streamBalanceGuard.ObserveStreamingOutput(ctx, toolBytes); topUpErr != nil {
							abortTopUp(topUpErr)
							return
						}
						recordFirstToken()
						for _, tc := range choice.Delta.ToolCalls {
							if tc.Function.Name != "" {
								meter.addText(tc.Function.Name)
							}
							if tc.Function.Arguments != "" {
								meter.addText(tc.Function.Arguments)
							}
						}
					}
					for _, tc := range choice.Delta.ToolCalls {
						trimmedID := strings.TrimSpace(tc.ID)
						slot := -1
						if trimmedID != "" {
							if existingSlot, exists := idToSlot[trimmedID]; exists {
								slot = existingSlot
								if tc.Index != nil {
									explicitIndexToSlot[*tc.Index] = slot
								}
							}
						}
						if slot < 0 {
							if tc.Index != nil {
								idx := *tc.Index
								if existingSlot, exists := explicitIndexToSlot[idx]; exists {
									existing := toolCalls[existingSlot]
									if trimmedID != "" && existing.id != "" && existing.id != trimmedID {
										slot = len(toolCalls)
										toolCalls = append(toolCalls, &geminiStreamToolCallAccumulator{})
										explicitIndexToSlot[idx] = slot
									} else {
										slot = existingSlot
									}
								} else {
									slot = len(toolCalls)
									toolCalls = append(toolCalls, &geminiStreamToolCallAccumulator{})
									explicitIndexToSlot[idx] = slot
								}
							} else {
								if lastUnindexedSlot >= 0 {
									existing := toolCalls[lastUnindexedSlot]
									if trimmedID != "" && existing.id != "" && existing.id != trimmedID {
										slot = len(toolCalls)
										toolCalls = append(toolCalls, &geminiStreamToolCallAccumulator{})
										lastUnindexedSlot = slot
									} else {
										slot = lastUnindexedSlot
									}
								} else {
									slot = len(toolCalls)
									toolCalls = append(toolCalls, &geminiStreamToolCallAccumulator{})
									lastUnindexedSlot = slot
								}
							}
						}
						acc := toolCalls[slot]
						if trimmedID != "" {
							acc.id = trimmedID
							idToSlot[trimmedID] = slot
						}
						if name := strings.TrimSpace(tc.Function.Name); name != "" {
							if acc.name == "" {
								acc.name = name
							} else if trimmedID == "" && !strings.HasPrefix(name, acc.name) {
								acc.name += name
							}
						}
						if tc.Function.Arguments != "" {
							_, _ = acc.args.WriteString(tc.Function.Arguments)
						}
					}
				}
				if choice.Delta.Content != nil && *choice.Delta.Content != "" {
					if err := ctx.Err(); err != nil {
						result.ClientDisconnect = true
						streamErr = err
						terminal = true
						return
					}
					if topUpErr := streamBalanceGuard.ObserveStreamingOutput(ctx, len(*choice.Delta.Content)); topUpErr != nil {
						abortTopUp(topUpErr)
						return
					}
					meter.addText(*choice.Delta.Content)
					recordFirstToken()
					if err := write(geminiBridgePayload(*choice.Delta.Content, model, "", nil)); err != nil {
						streamErr = err
						terminal = true
						return
					}
				}
				if choice.FinishReason != nil && *choice.FinishReason != "" {
					finish = geminiBridgeFinishReason(*choice.FinishReason)
					successfulChatFinish = true
					if result.Usage.OutputTokens > 0 {
						hasFinalOutput = true
					}
				}
			}
		}
		if streamErr != nil && (parsed.eventType == "response.completed" || parsed.eventType == "response.done" ||
			(protocol == APIProtocolChatCompletions && successfulChatFinish)) {
			// A successful terminal supersedes a preceding provider error.
			streamErr = nil
			financialFailure = false
			policyFailure = false
			result.PolicyRefusalBilled = false
			result.NonBillableUpstreamError = false
		}
	}
	var scanErr error
	if keepaliveInterval <= 0 {
		for !terminal && !result.ClientDisconnect && ctx.Err() == nil && scanner.Scan() {
			consume(parser.AddLine(scanner.Text()))
		}
		scanErr = scanner.Err()
	} else {
		type scanEvent struct {
			line string
			err  error
		}
		events := make(chan scanEvent, 16)
		done := make(chan struct{})
		sendEvent := func(ev scanEvent) bool {
			select {
			case events <- ev:
				return true
			case <-done:
				return false
			}
		}
		go func() {
			defer close(events)
			// Must run before close(events): LIFO; a send on a closed channel would panic.
			defer func() {
				if recovered := recover(); recovered != nil {
					logSSEReaderPanic("service.gemini_messages_compat", "Gemini OpenAI compat", recovered)
					_ = sendEvent(scanEvent{err: errGatewaySSEPanic})
				}
			}()
			for scanner.Scan() {
				if !sendEvent(scanEvent{line: scanner.Text()}) {
					return
				}
			}
			if err := scanner.Err(); err != nil {
				_ = sendEvent(scanEvent{err: err})
			}
		}()
		defer close(done)

		keepaliveTimer := time.NewTimer(keepaliveInterval)
		defer keepaliveTimer.Stop()

	scanLoop:
		for !terminal && !result.ClientDisconnect && ctx.Err() == nil {
			select {
			case ev, ok := <-events:
				if !ok {
					break scanLoop
				}
				if ev.err != nil {
					scanErr = ev.err
					break scanLoop
				}
				consume(parser.AddLine(ev.line))
			case <-keepaliveTimer.C:
				elapsed := time.Since(lastClientWriteAt)
				if elapsed < keepaliveInterval {
					keepaliveTimer.Reset(keepaliveInterval - elapsed)
					continue
				}
				if err := writeKeepalive(); err != nil {
					streamErr = err
					break scanLoop
				}
				keepaliveTimer.Reset(keepaliveInterval)
			case <-ctx.Done():
				result.ClientDisconnect = true
				streamErr = ctx.Err()
				break scanLoop
			}
		}
	}
	consume(parser.Finish())
	if streamErr == nil {
		streamErr = scanErr
	}
	if errors.Is(streamErr, errGatewaySSEPanic) {
		result.PolicyRefusalBilled = policyFailure
		result.IncompleteStream = !result.NonBillableUpstreamError
		if !result.ClientDisconnect {
			payload, _ := json.Marshal(map[string]any{"error": map[string]any{
				"code": streamStatus, "status": googleapi.HTTPStatusToGoogleStatus(streamStatus), "message": streamMessage,
			}, "usageMetadata": metadata})
			_ = write(payload)
		}
		return result, meter.tokens(), hasFinalOutput, errGatewaySSEPanic
	}
	if ctx.Err() != nil {
		result.ClientDisconnect = true
		streamErr = ctx.Err()
	}
	if streamErr == nil && !terminal {
		streamErr = io.ErrUnexpectedEOF
	}
	if streamErr == nil && metadata == nil {
		streamErr = errors.New("gemini upstream stream omitted usage")
	}
	if streamErr != nil {
		result.PolicyRefusalBilled = policyFailure
		result.IncompleteStream = !result.NonBillableUpstreamError
		if financialFailure {
			WriteUpstreamFinancialError(c, http.StatusPaymentRequired, nil)
			return result, meter.tokens(), hasFinalOutput, streamErr
		}
		if !result.ClientDisconnect {
			payload, _ := json.Marshal(map[string]any{"error": map[string]any{
				"code": streamStatus, "status": googleapi.HTTPStatusToGoogleStatus(streamStatus), "message": streamMessage,
			}, "usageMetadata": metadata})
			_ = write(payload)
		}
		return result, meter.tokens(), hasFinalOutput, streamErr
	}
	dropTruncatedTools := finish == "MAX_TOKENS"
	finalParts := make([]map[string]any, 0, len(toolCalls))
	for _, acc := range toolCalls {
		if acc == nil || acc.name == "" {
			continue
		}
		args, complete := parseGeminiToolCallArgsString(acc.args.String())
		if dropTruncatedTools && !complete {
			continue
		}
		fc := map[string]any{
			"name": acc.name,
			"args": args,
		}
		if acc.id != "" {
			fc["id"] = acc.id
		}
		finalParts = append(finalParts, map[string]any{"functionCall": fc})
	}
	groundingMeta := grounding.metadata()
	if len(finalParts) > 0 {
		return result, meter.tokens(), hasFinalOutput, write(geminiBridgePartsPayloadWithGrounding(finalParts, model, finish, metadata, groundingMeta))
	}
	return result, meter.tokens(), hasFinalOutput, write(geminiBridgePartsPayloadWithGrounding([]map[string]any{{"text": ""}}, model, finish, metadata, groundingMeta))
}

func extractGeminiBridgeErrorMessage(raw []byte) string {
	for _, path := range []string{"response.error.message", "error.message", "message"} {
		if message := gjson.GetBytes(raw, path).String(); message != "" {
			return message
		}
	}
	return "Gemini upstream request failed"
}

func geminiBridgeFailureStatus(raw []byte, eventType string, root gjson.Result, stream bool) (int, bool) {
	status := root.Get("response.status").String()
	if status == "" {
		status = root.Get("status").String()
	}
	explicitError := eventType == "error" || eventType == "response.failed" ||
		root.Get("type").String() == "error" || root.Get("type").String() == "response.failed" ||
		root.Get("status").String() == "failed" || root.Get("response.status").String() == "failed"
	for _, choice := range root.Get("choices").Array() {
		if choice.Get("finish_reason").String() == "error" {
			explicitError = true
		}
	}
	// Only buffered answers may carry harmless relay notes; explicit failures always win.
	if !explicitError && (stream || !geminiBridgeJSONHasAnswer(root)) {
		explicitError = openAIErrorValuePresent(root.Get("error")) || openAIErrorValuePresent(root.Get("response.error"))
	}
	if explicitError || eventType == "response.cancelled" || eventType == "response.canceled" || status == "cancelled" || status == "canceled" {
		code := firstNonEmpty(openAIStreamFailedEventErrorCode(raw), gjson.GetBytes(raw, "code").String())
		if strings.EqualFold(code, "input_too_small") || isOpenAINonBillableRequestError("", raw) {
			return http.StatusBadRequest, explicitError
		}
		if isOpenAIDeterministicClientErrorMessage("", raw) {
			return openAIDeterministicClientHTTPStatus("", raw), explicitError
		}
		return openAIStreamFailedEventSemanticStatus(raw, extractGeminiBridgeErrorMessage(raw)), explicitError
	}
	return 0, false
}

func geminiBridgeJSONHasAnswer(root gjson.Result) bool {
	for _, choice := range root.Get("choices").Array() {
		message := choice.Get("message")
		for _, field := range []string{"content", "reasoning_content", "reasoning"} {
			value := message.Get(field)
			if value.Type == gjson.String && strings.TrimSpace(value.String()) != "" {
				return true
			}
		}
		for _, part := range message.Get("content").Array() {
			if strings.TrimSpace(part.Get("text").String()) != "" {
				return true
			}
		}
		if strings.TrimSpace(message.Get("function_call.name").String()) != "" {
			return true
		}
		for _, tool := range message.Get("tool_calls").Array() {
			if strings.TrimSpace(tool.Get("function.name").String()) != "" {
				return true
			}
		}
	}
	return root.Get("status").String() == "completed" && len(root.Get("output").Array()) > 0
}

func geminiBridgeNonBillableFailure(raw []byte) bool {
	policy, _, _ := detectOpenAICyberPolicy(raw)
	return !policy
}
