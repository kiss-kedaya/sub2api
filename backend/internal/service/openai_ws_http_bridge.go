package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	openAIWSClientReadLimitBytesDefault     int64 = 64 * 1024 * 1024
	openAIWSHTTPBridgeThresholdBytesDefault int64 = 15 * 1024 * 1024
	openAIWSHTTPBridgeErrorBodyLimitBytes         = 64 * 1024
)

const openAIWSHTTPBridgeToolStateContextKey = "openai_ws_http_bridge_tool_state"

type openAIWSHTTPBridgeToolState struct {
	ClientMapping apicompat.ResponsesClientToolMapping
	LoweredTools  json.RawMessage
}

func openAIWSHTTPBridgeToolStateFromContext(c *gin.Context) (openAIWSHTTPBridgeToolState, bool) {
	if c == nil {
		return openAIWSHTTPBridgeToolState{}, false
	}
	value, ok := c.Get(openAIWSHTTPBridgeToolStateContextKey)
	state, typed := value.(openAIWSHTTPBridgeToolState)
	return state, ok && typed
}

func setOpenAIWSHTTPBridgeToolState(c *gin.Context, state openAIWSHTTPBridgeToolState) {
	if c == nil {
		return
	}
	state.LoweredTools = append(json.RawMessage(nil), state.LoweredTools...)
	c.Set(openAIWSHTTPBridgeToolStateContextKey, state)
}

func decodeOpenAIWSHTTPBridgeLoweredTools(raw json.RawMessage) []any {
	if len(raw) == 0 {
		return nil
	}
	var tools []any
	if err := json.Unmarshal(raw, &tools); err != nil {
		return nil
	}
	return tools
}

// Both callers supply an already-normalized object (json.Marshal in
// prepareOpenAIWSHTTPBridgeBody / tool adaptation). It has unique keys. Only
// copy tools; unmarshalling every raw field would copy the full conversation.
func openAIWSHTTPBridgeRawField(body []byte, name string) (json.RawMessage, bool) {
	value := gjson.Get(openAIWSPayloadStringView(body), name)
	if !value.Exists() {
		return nil, false
	}
	return json.RawMessage(value.Raw), true
}

func openAIWSHTTPBridgeToolUpstreamName(account *Account) string {
	if account != nil && account.Platform == PlatformGrok {
		return "Grok WS HTTP bridge"
	}
	return "OpenAI WS HTTP bridge"
}

// ResolveOpenAIWSClientFirstMessageTimeout returns the effective client ingress deadline.
func ResolveOpenAIWSClientFirstMessageTimeout(cfg *config.Config) time.Duration {
	seconds := config.DefaultOpenAIWSClientFirstMessageTimeoutSeconds
	if cfg != nil && cfg.Gateway.OpenAIWS.ClientFirstMessageTimeoutSeconds > 0 {
		seconds = cfg.Gateway.OpenAIWS.ClientFirstMessageTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

func ResolveOpenAIWSClientReadLimitBytes(cfg *config.Config) int64 {
	if cfg == nil || cfg.Gateway.OpenAIWS.ClientReadLimitBytes <= 0 {
		return openAIWSClientReadLimitBytesDefault
	}
	return cfg.Gateway.OpenAIWS.ClientReadLimitBytes
}

func (s *OpenAIGatewayService) openAIWSHTTPBridgeEnabled() bool {
	return s != nil && s.cfg != nil && s.cfg.Gateway.OpenAIWS.HTTPBridgeEnabled
}

func (s *OpenAIGatewayService) openAIWSHTTPBridgeThresholdBytes() int64 {
	if s == nil || s.cfg == nil || s.cfg.Gateway.OpenAIWS.HTTPBridgeThresholdBytes <= 0 {
		return openAIWSHTTPBridgeThresholdBytesDefault
	}
	return s.cfg.Gateway.OpenAIWS.HTTPBridgeThresholdBytes
}

func (s *OpenAIGatewayService) shouldBridgeOpenAIWSHTTP(account *Account, payloadBytes int, previousResponseID string) bool {
	if account != nil && account.Platform == PlatformGrok {
		return true
	}
	if !s.openAIWSHTTPBridgeEnabled() {
		return false
	}
	if strings.TrimSpace(previousResponseID) != "" {
		return false
	}
	threshold := s.openAIWSHTTPBridgeThresholdBytes()
	return threshold > 0 && int64(payloadBytes) >= threshold
}

// UsesOpenAIWSHTTPBridge reports whether Responses WebSocket ingress for this
// account bridges each turn over stateless upstream HTTP rather than holding a
// stateful upstream WebSocket session.
func (s *OpenAIGatewayService) UsesOpenAIWSHTTPBridge(account *Account) bool {
	if account == nil {
		return false
	}
	if account.Platform == PlatformGrok {
		return true
	}
	if s == nil || s.cfg == nil || !s.cfg.Gateway.OpenAIWS.ModeRouterV2Enabled {
		return false
	}
	return account.ResolveOpenAIResponsesWebSocketV2Mode(s.cfg.Gateway.OpenAIWS.IngressModeDefault) == OpenAIWSIngressModeHTTPBridge
}

// CheckOpenAIWSHTTPBridgeStickyRebind verifies on turn > 1 of an HTTP-bridge
// WebSocket connection whether the canonical Redis sticky binding for
// (groupID, sessionHash) has moved to a different healthy account in the same
// group. Stateful upstream WebSocket modes (ctx_pool / passthrough / dedicated)
// are never disturbed.
//
// When the binding still points to currentAccount, its TTL is refreshed so
// long-lived active connections do not expire out of sticky routing. When the
// binding has expired, it is re-anchored via CAS only if unbound.
func (s *OpenAIGatewayService) CheckOpenAIWSHTTPBridgeStickyRebind(
	ctx context.Context,
	groupID *int64,
	platform string,
	sessionHash string,
	currentAccount *Account,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requiredTransport OpenAIUpstreamTransport,
	requiredCapability OpenAIEndpointCapability,
) (int64, bool) {
	if s == nil || s.cache == nil || currentAccount == nil || strings.TrimSpace(sessionHash) == "" {
		return 0, false
	}
	if !s.UsesOpenAIWSHTTPBridge(currentAccount) {
		return 0, false
	}

	canonicalAccountID, err := s.getLiveStickySessionAccountID(ctx, groupID, sessionHash)
	if err != nil {
		if errors.Is(err, ErrStickySessionNotFound) && !gatewayProfitControlGateActive(ctx) && !preserveOpenAIGuardianParentBinding(ctx, sessionHash) {
			_ = s.setStickySessionAccountIDUnlessRebound(ctx, groupID, sessionHash, currentAccount.ID, nil, s.openAIStickySessionTTL())
		}
		return 0, false
	}
	if canonicalAccountID <= 0 {
		if !gatewayProfitControlGateActive(ctx) && !preserveOpenAIGuardianParentBinding(ctx, sessionHash) {
			_ = s.setStickySessionAccountIDUnlessRebound(ctx, groupID, sessionHash, currentAccount.ID, nil, s.openAIStickySessionTTL())
		}
		return 0, false
	}
	if canonicalAccountID == currentAccount.ID {
		_ = s.refreshStickySessionTTL(ctx, groupID, sessionHash, s.openAIStickySessionTTL())
		return 0, false
	}
	if excludedIDs != nil {
		if _, excluded := excludedIDs[canonicalAccountID]; excluded {
			return 0, false
		}
	}

	platform = NormalizeOpenAICompatiblePlatform(platform)
	target, err := s.getSchedulableAccount(ctx, canonicalAccountID)
	if err != nil || target == nil {
		return 0, false
	}
	if shouldClearStickySession(target, requestedModel) {
		return 0, false
	}
	if !s.openAIAccountMatchesSchedulingGroup(target, groupID) {
		return 0, false
	}
	if !isOpenAICompatibleAccountEligibleForRequest(withoutOpenAISIWCCapabilityMask(ctx, OpenAISIWCCapabilityNativeCompaction), target, platform, requestedModel, false, requiredCapability) {
		return 0, false
	}
	if accountRequiresOpenAICompactCapability(ctx, target) && openAICompactSupportTier(target) == 0 {
		return 0, false
	}
	if s.isOpenAIAccountRequestRuntimeBlocked(ctx, target, requestedModel, false) {
		return 0, false
	}
	if s.needsUpstreamChannelRestrictionCheck(ctx, groupID) &&
		s.isUpstreamModelRestrictedByChannel(ctx, *groupID, target, requestedModel, false) {
		return 0, false
	}
	if !parentHealthyForShadow(target, s.parentAccountLookup(ctx)) {
		return 0, false
	}
	if !s.isOpenAIAccountTransportCompatible(target, requiredTransport) {
		return 0, false
	}
	if _, vetoed, _ := s.ProfitControlVetoLatest(ctx, target); vetoed {
		return 0, false
	}
	return canonicalAccountID, true
}

func (s *OpenAIGatewayService) shouldBridgeOpenAIWSPassthroughFirstMessage(account *Account, payload []byte) bool {
	if account != nil && account.Platform == PlatformGrok {
		return true
	}
	if !s.openAIWSHTTPBridgeEnabled() || int64(len(payload)) < s.openAIWSHTTPBridgeThresholdBytes() {
		return false
	}
	if !json.Valid(payload) {
		return false
	}

	i := skipOpenAIWSJSONSpace(payload, 0)
	if i >= len(payload) || payload[i] != '{' {
		return false
	}
	i++
	eventType := "response.create"
	previousResponseID := ""
	typeSeen, previousResponseIDSeen := false, false
	for {
		i = skipOpenAIWSJSONSpace(payload, i)
		if payload[i] == '}' {
			break
		}
		keyStart := i
		keyEnd := scanOpenAIWSJSONString(payload, keyStart)
		i = skipOpenAIWSJSONSpace(payload, keyEnd)
		i++ // json.Valid guarantees the colon.
		i = skipOpenAIWSJSONSpace(payload, i)
		valueStart := i
		i = skipOpenAIWSJSONValue(payload, i)

		key := ""
		// A critical key is at most 20 decoded bytes. The generous encoded bound
		// covers escaped spellings without allocating attacker-sized key strings.
		if keyEnd-keyStart <= 128 {
			_ = json.Unmarshal(payload[keyStart:keyEnd], &key)
		}
		switch key {
		case "type":
			if typeSeen {
				return false
			}
			typeSeen = true
			var value *string
			if err := json.Unmarshal(payload[valueStart:i], &value); err != nil {
				return false
			}
			if value == nil || strings.TrimSpace(*value) == "" {
				eventType = "response.create"
			} else {
				eventType = strings.TrimSpace(*value)
			}
		case "previous_response_id":
			if previousResponseIDSeen {
				return false
			}
			previousResponseIDSeen = true
			var value *string
			if err := json.Unmarshal(payload[valueStart:i], &value); err != nil {
				return false
			}
			if value != nil {
				previousResponseID = strings.TrimSpace(*value)
			}
		}
		i = skipOpenAIWSJSONSpace(payload, i)
		if payload[i] == ',' {
			i++
		}
	}
	return eventType == "response.create" && previousResponseID == ""
}

func skipOpenAIWSJSONSpace(payload []byte, i int) int {
	for i < len(payload) {
		switch payload[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func scanOpenAIWSJSONString(payload []byte, i int) int {
	for i++; i < len(payload); i++ {
		switch payload[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(payload)
}

func skipOpenAIWSJSONValue(payload []byte, i int) int {
	if payload[i] == '"' {
		return scanOpenAIWSJSONString(payload, i)
	}
	if payload[i] != '{' && payload[i] != '[' {
		for i < len(payload) && payload[i] != ',' && payload[i] != '}' {
			i++
		}
		return i
	}
	depth := 0
	for ; i < len(payload); i++ {
		switch payload[i] {
		case '"':
			i = scanOpenAIWSJSONString(payload, i) - 1
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(payload)
}

func prepareOpenAIWSHTTPBridgeBody(account *Account, payload []byte) ([]byte, error) {
	var body map[string]any
	if err := decodeOpenAIJSONUseNumber(payload, &body); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, errors.New("response.create payload must be a JSON object")
	}
	delete(body, "type")
	delete(body, "generate")
	delete(body, "previous_response_id")
	deleteOpenAIResponsesNoneReasoningEffortFromObject(account, body)
	body["stream"] = true
	return json.Marshal(body)
}

type openAIWSToolCallReplayCollector struct {
	items    []json.RawMessage
	seen     map[string]struct{}
	allItems []json.RawMessage
	allSeen  map[string]struct{}
	hasVideo bool
}

func (c *openAIWSToolCallReplayCollector) observeItem(item gjson.Result) {
	// Video replay requires the entire output in order, including encrypted
	// reasoning. A client read can omit execution in the response, but the
	// replayed input must specify it. Only patch our copy of the item.
	typ := strings.TrimSpace(item.Get("type").String())
	if isCodexVideoCallItemType(typ) {
		c.hasVideo = true
		if typ == "video_read_call" && item.Get("execution").Type == gjson.Null &&
			item.Get("video_id").String() != "" && item.Get("file_id").String() == "" {
			if raw, err := sjson.Set(item.Raw, "execution", "client"); err == nil {
				item = gjson.Parse(raw)
			}
		}
	}
	c.addAllItem(item)
	if !c.hasVideo {
		c.addItem(item)
	}
}

func (c *openAIWSToolCallReplayCollector) AddEvent(eventType string, message []byte) {
	switch strings.TrimSpace(eventType) {
	case "response.output_item.done":
		c.observeItem(gjson.GetBytes(message, "item"))
	case "response.completed", "response.done":
		output := gjson.GetBytes(message, "response.output")
		if !output.IsArray() {
			return
		}
		for _, item := range output.Array() {
			c.observeItem(item)
		}
	}
}

// Items/AllItems 返回浅拷贝头数组；正文由 collector 独立分配且此后不可变，
// 调用方按 replay 所有权不变式共享持有。
func (c *openAIWSToolCallReplayCollector) Items() []json.RawMessage {
	if c.hasVideo {
		return c.AllItems()
	}
	return slices.Clone(c.items)
}

func (c *openAIWSToolCallReplayCollector) AllItems() []json.RawMessage {
	return slices.Clone(c.allItems)
}

func (c *openAIWSToolCallReplayCollector) addAllItem(item gjson.Result) {
	if !item.Exists() || item.Type != gjson.JSON {
		return
	}
	raw := strings.TrimSpace(item.Raw)
	if raw == "" || !strings.HasPrefix(raw, "{") || strings.TrimSpace(item.Get("type").String()) == "" {
		return
	}
	key := strings.TrimSpace(item.Get("id").String())
	if key == "" {
		key = strings.TrimSpace(item.Get("call_id").String())
	}
	if key == "" {
		key = raw
	}
	if c.allSeen == nil {
		c.allSeen = make(map[string]struct{})
	}
	if _, ok := c.allSeen[key]; ok {
		return
	}
	c.allSeen[key] = struct{}{}
	c.allItems = append(c.allItems, json.RawMessage(raw))
}

func (c *openAIWSToolCallReplayCollector) addItem(item gjson.Result) {
	if !item.Exists() || item.Type != gjson.JSON {
		return
	}
	raw := strings.TrimSpace(item.Raw)
	if raw == "" || !strings.HasPrefix(raw, "{") {
		return
	}
	if !isCodexToolCallContextItemType(item.Get("type").String()) {
		return
	}
	key := strings.TrimSpace(item.Get("id").String())
	if key == "" {
		key = strings.TrimSpace(item.Get("call_id").String())
	}
	if key == "" {
		key = raw
	}
	if c.seen == nil {
		c.seen = make(map[string]struct{})
	}
	if _, ok := c.seen[key]; ok {
		return
	}
	c.seen[key] = struct{}{}
	c.items = append(c.items, json.RawMessage(raw))
}

func buildOpenAIWSHTTPBridgeErrorEvent(statusCode int, message string) []byte {
	message = strings.TrimSpace(message)
	if message == "" {
		message = http.StatusText(statusCode)
	}
	if message == "" {
		message = "upstream request failed"
	}
	event := map[string]any{
		"type":   "error",
		"status": statusCode,
		"error": map[string]any{
			"type":    "upstream_error",
			"message": message,
		},
	}
	body, err := json.Marshal(event)
	if err != nil {
		return []byte(`{"type":"error","error":{"type":"upstream_error","message":"upstream request failed"}}`)
	}
	return body
}

func buildOpenAIWSHTTPBridgeFailedEvent(responseID, model string, source []byte, fallbackMessage string) []byte {
	errorType := strings.TrimSpace(gjson.GetBytes(source, "error.type").String())
	if errorType == "" {
		errorType = strings.TrimSpace(gjson.GetBytes(source, "response.error.type").String())
	}
	code := strings.TrimSpace(gjson.GetBytes(source, "error.code").String())
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(source, "response.error.code").String())
	}
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(source, "code").String())
	}
	if code == "" {
		code = "upstream_error"
	}
	message := extractOpenAISSEErrorMessageRaw(source)
	if message == "" {
		message = strings.TrimSpace(fallbackMessage)
	}
	if message == "" {
		message = "Upstream response failed"
	}
	errorBody := map[string]any{"code": code, "message": message}
	if errorType != "" {
		errorBody["type"] = errorType
	}
	response := map[string]any{
		"id": responseID, "object": "response", "status": "failed",
		"output": []any{}, "error": errorBody, "created_at": time.Now().Unix(),
	}
	if model = strings.TrimSpace(model); model != "" {
		response["model"] = model
	}
	body, err := json.Marshal(map[string]any{"type": "response.failed", "sequence_number": gjson.GetBytes(source, "sequence_number").Int(), "response": response})
	if err != nil {
		return []byte(`{"type":"response.failed","sequence_number":0,"response":{"status":"failed","output":[],"error":{"code":"upstream_error","message":"Upstream response failed"}}}`)
	}
	return body
}

func (s *OpenAIGatewayService) proxyOpenAIWSHTTPBridgeTurn(
	ctx context.Context,
	c *gin.Context,
	account *Account,
	token string,
	payload []byte,
	payloadBytes int,
	originalModel string,
	imageBillingModel string,
	imageSizeTier string,
	imageInputSize string,
	grokCacheIdentity string,
	turn int,
	writeClientMessage func([]byte) error,
) (*OpenAIForwardResult, error) {
	if s == nil {
		return nil, errors.New("service is nil")
	}
	if s.httpUpstream == nil {
		return nil, errors.New("openai http upstream is nil")
	}
	if account == nil {
		return nil, errors.New("account is nil")
	}
	if writeClientMessage == nil {
		return nil, errors.New("client websocket writer is nil")
	}
	responseModelObserver := &upstreamResponseModelObserver{}

	body, err := prepareOpenAIWSHTTPBridgeBody(account, payload)
	if err != nil {
		return nil, fmt.Errorf("prepare http bridge body: %w", err)
	}
	grokIntentSourceBody := append([]byte(nil), body...)
	_, grokExplicitToolsField := openAIWSHTTPBridgeRawField(grokIntentSourceBody, "tools")
	grokExplicitToolIntent := account.Platform == PlatformGrok && hasGrokResponsesToolIntent(grokIntentSourceBody)
	var clientToolMapping apicompat.ResponsesClientToolMapping
	functionToolUpstream := (account.Platform == PlatformOpenAI && account.Type == AccountTypeAPIKey) || account.Platform == PlatformGrok
	if functionToolUpstream {
		if account.Platform == PlatformGrok {
			body, err = sanitizeGrokResponsesInput(body)
			if err != nil {
				return nil, fmt.Errorf("sanitize Grok WS HTTP bridge input: %w", err)
			}
		}
		inheritedState, _ := openAIWSHTTPBridgeToolStateFromContext(c)
		inheritedLoweredTools := decodeOpenAIWSHTTPBridgeLoweredTools(inheritedState.LoweredTools)
		body, clientToolMapping, err = adaptResponsesClientToolsForFunctionUpstreamWithMapping(
			body,
			openAIWSHTTPBridgeToolUpstreamName(account),
			inheritedState.ClientMapping,
			inheritedLoweredTools,
		)
		if err != nil {
			return nil, fmt.Errorf("adapt %s client tools: %w", openAIWSHTTPBridgeToolUpstreamName(account), err)
		}
		if account.Platform == PlatformGrok && !grokExplicitToolsField && !grokExplicitToolIntent && len(inheritedLoweredTools) > 0 && hasGrokResponsesToolIntent(body) {
			// This continuation omitted tools, so the pre-adapter source cannot
			// represent the effective inherited declarations. Cache routing must
			// see the rehydrated tool intent or it will replace client functions
			// with the native-search tool-free route. Explicit current-turn tool
			// intent still uses the original pre-sanitization source above.
			// bodytop-ok: scratch copy, rewritten in place here. It must never be passed
			// to RequestBodyTop: that index is keyed by slice identity and would answer
			// from the previous contents.
			grokIntentSourceBody = append(grokIntentSourceBody[:0], body...)
		}
		loweredTools := inheritedState.LoweredTools
		if currentTools, present := openAIWSHTTPBridgeRawField(body, "tools"); present {
			loweredTools = currentTools
		}
		setOpenAIWSHTTPBridgeToolState(c, openAIWSHTTPBridgeToolState{
			ClientMapping: clientToolMapping,
			LoweredTools:  loweredTools,
		})
	}
	if account.Platform != PlatformGrok && isOpenAIResponsesLiteWebSocketPayload(nil, payload) {
		liteBody, liteChanged, liteErr := normalizeOpenAIResponsesLitePayloadForAccount(body, account)
		if liteErr != nil {
			return nil, fmt.Errorf("normalize responses Lite payload: %w", liteErr)
		}
		if liteChanged {
			body = liteBody
		}
	}

	buildUpstreamRequest := func(requestBody []byte) (*http.Request, error) {
		upstreamCtx, releaseUpstreamCtx := detachUpstreamContext(ctx)
		defer releaseUpstreamCtx()
		var upstreamReq *http.Request
		var buildErr error
		if account.Platform == PlatformGrok {
			upstreamReq, buildErr = buildGrokResponsesRequest(upstreamCtx, c, account, requestBody, token, grokCacheIdentity, s.cfg, s.settingService)
		} else {
			upstreamReq, buildErr = s.buildUpstreamRequestOpenAIPassthrough(upstreamCtx, c, account, requestBody, token)
		}
		if buildErr != nil {
			return nil, buildErr
		}
		if account.Platform != PlatformGrok && isOpenAIResponsesLiteWebSocketPayload(nil, payload) {
			upstreamReq.Header.Set(responsesLiteHeader, "true")
		}
		return upstreamReq, nil
	}
	if account.Platform == PlatformGrok {
		upstreamModel := resolveGrokWSUpstreamModel(account, body, originalModel)
		body, err = patchGrokResponsesBody(body, upstreamModel)
		if err != nil {
			return nil, err
		}
		grokMixedCacheIntentBody := append([]byte(nil), body...)
		body, err = applyGrokResponsesCacheIdentity(body, grokIntentSourceBody, grokCacheIdentity, account.IsGrokOAuth())
		if err != nil {
			return nil, fmt.Errorf("apply grok prompt cache identity: %w", err)
		}
		body, err = applyGrokFreeRequestToolCacheRoute(c, body, grokMixedCacheIntentBody, account, grokCacheIdentity)
		if err != nil {
			return nil, fmt.Errorf("apply grok Free function-tool cache route: %w", err)
		}
	}
	actualModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if actualModel == "" {
		actualModel = canonicalOpenAIAccountSchedulingModel(account, originalModel)
	}
	SetOpsUpstreamModel(c, actualModel)

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	if c != nil {
		c.Set("openai_passthrough", true)
		c.Set("openai_ws_http_bridge", true)
	}

	bridgeClientCtx := ctx
	if bridgeClientCtx == nil || bridgeClientCtx.Done() == nil {
		bridgeClientCtx = openAIClientContext(ctx, c)
	}
	turnStart := time.Now()
	rejectedFieldRetryState := newOpenAIResponsesRejectedFieldRetryState(body)
	var resp *http.Response
	for {
		upstreamReq, buildErr := buildUpstreamRequest(body)
		if buildErr != nil {
			return nil, buildErr
		}
		SetActualOpenAIUpstreamEndpoint(c, openAIActualResponsesUpstreamEndpoint(c))
		resp, err = s.doOpenAIUpstreamWithHeaderCancel(bridgeClientCtx, upstreamReq, proxyURL, account)
		if err != nil {
			if clientErr := openAIClientErr(bridgeClientCtx); clientErr != nil {
				if errors.Is(err, errOpenAIRequestNotSent) {
					return nil, clientErr
				}
				if zoCap := zerooutputdiag.CaptureFrom(ctx); zoCap != nil && !zoCap.HasHTTPAttempt() {
					zoCap.MarkNonHTTPRequestWritten()
				}
				return newClientGoneOpenAIForwardResult(
					c, account, body, originalModel, originalModel, actualModel, nil, true, turnStart,
				), clientErr
			}
			if turn == 1 {
				return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, err, true)
			}
			safeErr := sanitizeUpstreamErrorMessage(err.Error())
			clientError := buildOpenAIWSHTTPBridgeErrorEvent(http.StatusBadGateway, "Upstream request failed")
			if writeErr := writeClientMessage(clientError); writeErr == nil {
				markOpenAIWSClientVisibleFailure(c, "error", clientError)
			}
			return nil, fmt.Errorf("upstream http bridge request failed: %s", safeErr)
		}
		if resp.StatusCode < 400 {
			break
		}

		resp.Body = s.openAIBufferedBodyWithCancel(bridgeClientCtx, resp.Body)
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, openAIWSHTTPBridgeErrorBodyLimitBytes))
		_ = resp.Body.Close()
		if clientErr := openAIClientErr(bridgeClientCtx); clientErr != nil {
			return nil, clientErr
		}
		if errors.Is(readErr, errOpenAIUpstreamWaitLimit) {
			result := openAIStreamSilenceResult(resp, s.openAIStreamSilenceUsage(respBody), originalModel, originalModel, originalModel, true, turnStart)
			if writeErr := writeClientMessage(buildOpenAIWSHTTPBridgeErrorEvent(http.StatusGatewayTimeout, "Upstream did not respond in time")); writeErr != nil {
				return result, errors.Join(openAIStreamSilenceError(readErr), writeErr)
			}
			return result, openAIStreamSilenceError(readErr)
		}
		if account.Platform == PlatformGrok && resp.StatusCode == http.StatusForbidden && IsGlobalIPBlacklistResponse(respBody) {
			// This is a request-scoped Grok refusal. Preserve the real 403 for
			// the hook's fixed-price settlement without retrying or cooling the account.
			MarkGlobalIPBlacklistRejection(c)
			setOpsUpstreamError(c, resp.StatusCode, GlobalIPBlacklistSessionBlockedMessage(), "")
			clientError := buildOpenAIWSHTTPBridgeErrorEvent(resp.StatusCode, extractUpstreamErrorMessage(respBody))
			if writeErr := writeClientMessage(clientError); writeErr == nil {
				markOpenAIWSClientVisibleFailure(c, "error", clientError)
			}
			return nil, fmt.Errorf("%s %s", grokContentPolicyRejectionPrefix, extractUpstreamErrorMessage(respBody))
		}
		cyberHit := markOpenAICyberPolicyEvent(c, respBody, resp.StatusCode, nil)
		errMsg := extractUpstreamErrorMessage(respBody)
		invalidEncrypted := isOpenAIInvalidEncryptedContentError(resp.StatusCode, errMsg, respBody)
		if !invalidEncrypted && resp.StatusCode == http.StatusBadRequest {
			if reason, _ := classifyOpenAIWSErrorEventFromRaw(
				extractUpstreamErrorCode(respBody),
				gjson.GetBytes(respBody, "error.type").String(),
				errMsg,
			); reason == openAIWSFallbackReasonInvalidEncryptedContent {
				invalidEncrypted = true
			}
		}
		if invalidEncrypted {
			s.markOpenAIWSInvalidEncryptedContentLineageFromPayload(
				c, body, errMsg, "ingress_ws_http_bridge_invalid_encrypted_lineage_mark", account.ID, turn,
			)
		}
		retryBody, retryReason, changed, retryErr := normalizeOpenAIResponsesRejectedFieldRetryBodyForAccount(account, resp.StatusCode, body, respBody)
		if retryErr != nil {
			return nil, fmt.Errorf("normalize websocket http bridge rejected field retry: %w", retryErr)
		}
		if changed && rejectedFieldRetryState.Allow(retryBody) {
			logOpenAIWSModeInfo(
				"ingress_ws_http_bridge_rejected_field_retry account_id=%d turn=%d reason=%s",
				account.ID,
				turn,
				truncateOpenAIWSLogValue(retryReason, openAIWSLogValueMaxLen),
			)
			body = retryBody
			payloadBytes = len(body)
			continue
		}

		rawUpstreamMsg := strings.TrimSpace(extractUpstreamErrorMessage(respBody))
		upstreamMsg := sanitizeUpstreamErrorMessage(rawUpstreamMsg)
		if upstreamMsg == "" {
			upstreamMsg = http.StatusText(resp.StatusCode)
		}
		shouldFailover := s.shouldFailoverOpenAIUpstreamResponseForContext(ctx, account, resp.StatusCode, upstreamMsg, respBody)
		if account.Platform == PlatformGrok {
			shouldFailover = s.shouldFailoverGrokUpstreamError(resp.StatusCode, respBody)
			s.handleGrokAccountUpstreamError(withGrokTeamRateLimitModel(ctx, resolveGrokWSUpstreamModel(account, body, originalModel)), account, resp.StatusCode, resp.Header, respBody)
			if shouldFailover && (turn == 1 || resp.StatusCode == http.StatusTooManyRequests) {
				return nil, newOpenAIUpstreamFailoverError(resp.StatusCode, resp.Header, respBody, upstreamMsg, false)
			}
		} else if shouldFailover && (turn == 1 || resp.StatusCode == http.StatusTooManyRequests) {
			return nil, s.handleFailoverErrorResponsePassthrough(ctx, resp, c, account, body, respBody)
		}
		openAISafetyHit := false
		if !cyberHit {
			openAISafetyHit = MarkOpenAIUpstreamSafetyEvent(c, resp.StatusCode, respBody, resp.Header.Get("x-request-id"))
		}
		if account.Platform != PlatformGrok && !cyberHit && !openAISafetyHit && (shouldFailover || shouldCooldownOpenAITransientUpstreamError(resp.StatusCode, respBody)) {
			s.handleOpenAIAccountUpstreamError(ctx, account, resp.StatusCode, resp.Header, respBody, actualModel)
		}
		clientStatus := resp.StatusCode
		clientMsg := rawUpstreamMsg
		if IsUpstreamFinancialError(resp.StatusCode, respBody) || upstreamFinancialMessage(rawUpstreamMsg) {
			clientStatus = http.StatusBadGateway
			clientMsg = UpstreamUnavailableMessage
		} else if ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromo(rawUpstreamMsg) {
			clientMsg = ClientUpstreamErrorMessage(upstreamMsg)
		} else if clientMsg == "" {
			clientMsg = http.StatusText(resp.StatusCode)
		}
		clientError := buildOpenAIWSHTTPBridgeErrorEvent(clientStatus, clientMsg)
		if writeErr := writeClientMessage(clientError); writeErr == nil {
			markOpenAIWSClientVisibleFailure(c, "error", clientError)
		}
		if IsGrokModerationRefusalResponse(account.Platform, resp.StatusCode, respBody) {
			return nil, fmt.Errorf("%s %s", grokContentPolicyRejectionPrefix, upstreamMsg)
		}
		if invalidEncrypted {
			if !IsUpstreamFinancialError(resp.StatusCode, respBody) {
				MarkOpsRequestScopedError(c, openAIUpstreamClientErrorFallbackType)
			}
			return nil, fmt.Errorf("%w: upstream http bridge error: status=%d message=%s", ErrOpenAIInvalidEncryptedContent, resp.StatusCode, upstreamMsg)
		}
		return nil, fmt.Errorf("upstream http bridge error: status=%d message=%s", resp.StatusCode, upstreamMsg)
	}
	defer func() { _ = resp.Body.Close() }()
	if bridgeClientCtx != nil && bridgeClientCtx.Done() != nil {
		stopCancelBody := context.AfterFunc(bridgeClientCtx, func() { _ = resp.Body.Close() })
		defer stopCancelBody()
	}
	if account.Platform == PlatformGrok {
		s.updateGrokUsageFromResponse(withGrokTeamRateLimitModel(ctx, resolveGrokWSUpstreamModel(account, body, originalModel)), account, resp.Header, resp.StatusCode)
	}
	bridgeZOCap := zerooutputdiag.CaptureFrom(ctx)
	// When the real HTTPUpstream transport is active, zerooutputdiag.StartAttempt
	// + ObserveResponse + captureBody already track status, headers, and SSE frames.
	// Fall back to explicit non-HTTP observation only when no HTTP attempt was
	// recorded (e.g. direct/mocked HTTPUpstream implementations).
	observeBridgeFramesDirectly := bridgeZOCap != nil && !bridgeZOCap.HasHTTPAttempt()
	if observeBridgeFramesDirectly {
		bridgeZOCap.MarkNonHTTPRequestWritten()
	}

	responseID := ""
	usage := OpenAIUsage{}
	imageCounter := newOpenAIImageOutputCounter()
	var firstTokenMs *int
	reqStream := openAIWSPayloadBoolFromRaw(body, "stream", true)
	eventCount := 0
	tokenEventCount := 0
	terminalEventCount := 0
	replayCollector := &openAIWSToolCallReplayCollector{}
	// What the upstream produced for this turn, kept in case the client leaves before
	// the terminal event and the turn has to be billed from an estimate.
	var turnOutput apicompat.ResponsesOutputMeter
	guardCtx, streamBalanceGuard := balancePreauthorizationGuardForRequest(ctx, c)
	firstEventType := ""
	lastEventType := ""
	upstreamTerminalEvent := ""
	nonBillableUpstreamError := false
	sawDone := false
	wroteDownstream := false
	pendingClientMessages := make([][]byte, 0, 4)
	pendingClientMessageBytes := int64(0)
	capacityFailoverSuppressedLogged := false
	clientDisconnected := false
	officialOpenAIResponses := account != nil && account.Platform == PlatformOpenAI
	bareErrorPending := false
	var bareErrorPayload []byte
	bareErrorMessage := ""
	failureAccountSideEffectsApplied := false
	mappedModel := actualModel
	returnRequestedModel := ContextShouldReturnRequestedModel(c)
	needModelReplace := false
	var mappedModelBytes []byte
	if originalModel != "" {
		needModelReplace = mappedModel != "" && mappedModel != originalModel
		if needModelReplace {
			mappedModelBytes = []byte(mappedModel)
		}
	}

	resultWithUsage := func() *OpenAIForwardResult {
		imageCount := imageCounter.Count()
		result := &OpenAIForwardResult{
			RequestID:                     responseID,
			Usage:                         usage,
			Model:                         originalModel,
			UpstreamModel:                 mappedModel,
			UpstreamResponseModel:         responseModelObserver.Model(),
			UpstreamResponseModelConflict: responseModelObserver.Conflict(),
			UpstreamResponseServiceTier:   responseModelObserver.ServiceTier(),
			UpstreamEndpoint:              openAIActualResponsesUpstreamEndpoint(c),
			ServiceTier:                   resolvedOpenAIUpstreamServiceTierFromObserver(responseModelObserver, extractOpenAIServiceTierFromBody(nil, body)),
			ReasoningEffort:               ApplyThinkingEnabledFallback(extractOpenAIReasoningEffortFromBody(nil, body, mappedModel, originalModel), body, mappedModel),
			RequestedReasoningEffort:      CanonicalRequestedReasoningEffort(nil, body, originalModel, mappedModel),
			Stream:                        reqStream,
			OpenAIWSMode:                  true,
			UpstreamTerminalEvent:         upstreamTerminalEvent,
			NonBillableUpstreamError:      nonBillableUpstreamError,
			UpstreamHeaders:               buildWSUpstreamHeaders(resp.Header, responseID),
			ResponseHeaders:               cloneHeader(resp.Header),
			Duration:                      time.Since(turnStart),
			FirstTokenMs:                  firstTokenMs,
			ClientDisconnect:              clientDisconnected,
			IncompleteStream:              terminalEventCount == 0 && !nonBillableUpstreamError,
		}
		if replayInput := replayCollector.Items(); len(replayInput) > 0 {
			result.wsReplayInput = replayInput
			result.wsReplayInputExists = true
		}
		result.wsAccountFailoverReplayInput = replayCollector.AllItems()
		if imageCount > 0 {
			result.ImageCount = imageCount
			result.ImageSize = imageSizeTier
			result.ImageInputSize = imageInputSize
			result.ImageOutputSizes = imageCounter.Sizes()
			result.BillingModel = imageBillingModel
		}
		return result
	}

	maxLineSize := defaultMaxLineSize
	if s.cfg != nil {
		maxLineSize = streamengine.ResolveMaxLineSize(s.cfg.Gateway.MaxLineSize, defaultMaxLineSize)
	}
	if hasResponsesClientToolMapping(clientToolMapping) {
		resp.Body = newResponsesClientToolStreamBody(resp.Body, clientToolMapping, maxLineSize)
	}
	nativeReasoning := s.newDeepSeekNativeReasoningRecorder(c, account)
	scanner := bufio.NewScanner(resp.Body)
	scanBuf := streamengine.GetScannerBuf64K()
	streamengine.AttachScannerBuffer(scanner, scanBuf[:], maxLineSize)
	observeOpenAIStreamSilence(scanner, resp.Body, nil)
	defer streamengine.PutScannerBuf64K(scanBuf)

	pendingSSEEventType := ""
	invalidEncryptedTracker := &openAIWSInvalidEncryptedTurnTracker{
		svc:         s,
		groupID:     getOpenAIGroupIDFromContext(c),
		sessionHash: s.openAIWSLineageSessionHashFromContext(c, body),
		apiKeyID:    getAPIKeyIDFromContext(c),
		accountID:   account.ID,
		turn:        turn,
		logKey:      "ingress_ws_http_bridge_invalid_encrypted_lineage_mark",
		payload:     body,
	}
	defer invalidEncryptedTracker.flush()
	finalizeBareError := func() error {
		if !bareErrorPending {
			return nil
		}
		if !failureAccountSideEffectsApplied {
			failureAccountSideEffectsApplied = s.handleOpenAIWSFailureAccountSideEffects(ctx, account, mappedModel, resp.Header, bareErrorPayload)
		}
		upstreamTerminalEvent = "response.failed"
		if clientDisconnected {
			return nil
		}
		upstreamMessage := buildOpenAIWSHTTPBridgeFailedEvent(responseID, originalModel, bareErrorPayload, bareErrorMessage)
		clientMessage := upstreamMessage
		if IsUpstreamFinancialError(0, clientMessage) {
			clientMessage = redactUpstreamFinancialEvent(clientMessage, "response.failed")
		} else if rewritten, changed := sanitizeOpenAICapacityShedErrorCodeForClient(clientMessage); changed {
			clientMessage = rewritten
		}
		if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(clientMessage); changed {
			clientMessage = stripped
		}
		if ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromoBytes(clientMessage) {
			clientMessage = clientprivacy.JSON(clientMessage)
		}
		messages := append(pendingClientMessages, clientMessage)
		pendingClientMessages = nil
		pendingClientMessageBytes = 0
		for _, message := range messages {
			if err := writeClientMessage(message); err != nil {
				if isOpenAIWSClientDisconnectError(err) {
					clientDisconnected = true
					return nil
				}
				return fmt.Errorf("write synthesized websocket response.failed: %w", err)
			}
			wroteDownstream = true
		}
		markOpenAIWSClientVisibleFailure(c, "response.failed", upstreamMessage)
		return nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if eventType, ok := extractOpenAISSEEventLine(line); ok {
			pendingSSEEventType = eventType
			continue
		}
		if strings.TrimSpace(line) == "" {
			pendingSSEEventType = ""
			continue
		}
		data, ok := extractOpenAISSEDataLine(line)
		if !ok {
			continue
		}
		trimmedData := strings.TrimSpace(data)
		if trimmedData == "" {
			continue
		}
		if trimmedData == "[DONE]" {
			sawDone = true
			continue
		}

		upstreamMessage := []byte(openAICompatPayloadWithEventType(trimmedData, pendingSSEEventType))
		if normalized, changed := normalizeCompletedImageGenerationStatus(upstreamMessage); changed {
			upstreamMessage = normalized
		}
		eventType, eventResponseID, _ := parseOpenAIWSEventEnvelope(upstreamMessage)
		if nativeReasoning != nil {
			nativeReasoning.ObserveFrame(parseOpenAISSEDataFrame(upstreamMessage, eventType))
		}
		s.observeOpenAICompactionSSEFrame(ctx, account, originalModel, mappedModel, eventType, upstreamMessage)
		if sanitized, changed := sanitizeOpenAICompactionSSEDataForClient(upstreamMessage, eventType); changed {
			upstreamMessage = sanitized
		}
		responseModelObserver.ObserveOpenAI(upstreamMessage, eventType)
		turnOutput.ObserveEvent(eventType, upstreamMessage)
		if observeBridgeFramesDirectly {
			bridgeZOCap.ObserveNonHTTPPayload(eventType, upstreamMessage)
		}
		if responseID == "" && eventResponseID != "" {
			responseID = eventResponseID
		}
		if eventType != "" {
			eventCount++
			if firstEventType == "" {
				firstEventType = eventType
			}
			lastEventType = eventType
		}
		if isOpenAIWSTokenEvent(eventType) {
			tokenEventCount++
			if firstTokenMs == nil {
				ms := int(time.Since(turnStart).Milliseconds())
				firstTokenMs = &ms
			}
		}
		if openAIWSMessageShouldParseUsage(eventType, upstreamMessage) {
			parseOpenAIWSResponseUsageFromCompletedEvent(upstreamMessage, &usage)
		}
		cyberHit := false
		failedTerminal := openAIWSMessageIsFailedTerminal(eventType, upstreamMessage)
		if eventType == "error" || eventType == "response.failed" || failedTerminal {
			cyberHit = markOpenAICyberPolicyEvent(c, upstreamMessage, http.StatusOK, &usage)
			if !cyberHit {
				MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, upstreamMessage, "")
			}
		} else if eventType == "response.incomplete" || IsOpenAIRefusalStreamEvent(eventType, upstreamMessage) {
			MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, upstreamMessage, "")
		}
		imageCounter.AddSSEData(upstreamMessage)

		if returnRequestedModel {
			upstreamMessage = RewriteRequestedModelResponse(upstreamMessage, "realtime", originalModel)
		} else if needModelReplace && len(mappedModelBytes) > 0 && openAIWSEventMayContainModel(eventType) && strings.Contains(trimmedData, mappedModel) {
			upstreamMessage = replaceOpenAIWSMessageModel(upstreamMessage, mappedModel, originalModel)
		}
		if s.toolCorrector != nil && openAIWSEventMayContainToolCalls(eventType) && openAIWSMessageLikelyContainsToolCalls(upstreamMessage) {
			if corrected, changed := s.toolCorrector.CorrectToolCallsInSSEBytes(upstreamMessage); changed {
				upstreamMessage = corrected
			}
		}
		replayCollector.AddEvent(eventType, upstreamMessage)

		var upstreamEventErr error
		if (eventType == "response.completed" || eventType == "response.done") && !failedTerminal {
			nonBillableUpstreamError = false
		}
		if (eventType == "response.completed" || eventType == "response.done") && !failedTerminal {
			invalidEncryptedTracker.clearPending()
		}
		if officialOpenAIResponses && bareErrorPending && (eventType == "response.completed" || eventType == "response.done") && !failedTerminal {
			// Some upstreams emit a recoverable bare error before the authoritative
			// successful terminal. Do not replace that terminal with a synthetic
			// failure or retain side effects from the superseded error.
			bareErrorPending = false
			bareErrorPayload = nil
			bareErrorMessage = ""
		}
		suppressClientMessage := officialOpenAIResponses && bareErrorPending && eventType != "response.failed" && !failedTerminal
		grokModerationRefusal := false
		if failedTerminal {
			if eventType != "response.failed" && !invalidEncryptedTracker.pendingTargeted {
				failedCode, failedType, failedMsg := parseOpenAIWSResponseFailedErrorFields(upstreamMessage)
				if reason, _ := classifyOpenAIWSErrorEventFromRaw(failedCode, failedType, failedMsg); reason == openAIWSFallbackReasonInvalidEncryptedContent {
					invalidEncryptedTracker.record(failedMsg)
				}
			}
			grokModerationRefusal = IsGrokModerationRefusalFailure(account.Platform, upstreamMessage, nil)
			nonBillableUpstreamError = !cyberHit && !grokModerationRefusal
			bareErrorPending = false
			if grokModerationRefusal {
				errMessage := extractOpenAISSEErrorMessage(upstreamMessage)
				if errMessage == "" {
					errMessage = "upstream error event"
				}
				upstreamEventErr = fmt.Errorf("%s %s", grokContentPolicyRejectionPrefix, errMessage)
			}
		}
		if eventType == "error" || eventType == "response.failed" {
			errMessage := extractOpenAISSEErrorMessage(upstreamMessage)
			if errMessage == "" {
				errMessage = "upstream error event"
			}
			statusCode := openAIStreamFailureStatus(upstreamMessage, errMessage)
			shouldFailover := openAIStreamFailedEventShouldFailoverForContext(ctx, upstreamMessage, errMessage)
			if eventType == "error" {
				errCodeRaw, errTypeRaw, _ := parseOpenAIWSErrorEventFields(upstreamMessage)
				shouldFailover = openAIStreamErrorEventShouldFailoverForContext(ctx, upstreamMessage, errMessage)
				if account.Platform == PlatformGrok {
					if statusCode == http.StatusBadGateway {
						statusCode = openAIWSErrorHTTPStatusFromFields(errCodeRaw, errTypeRaw, errMessage)
					}
				}
				if reason, _ := classifyOpenAIWSErrorEventFromRaw(errCodeRaw, errTypeRaw, errMessage); reason == openAIWSFallbackReasonInvalidEncryptedContent {
					invalidEncryptedTracker.record(errMessage)
				}
			} else if eventType == "response.failed" && !invalidEncryptedTracker.pendingTargeted {
				failedCode, failedType, failedMsg := parseOpenAIWSResponseFailedErrorFields(upstreamMessage)
				if reason, _ := classifyOpenAIWSErrorEventFromRaw(failedCode, failedType, failedMsg); reason == openAIWSFallbackReasonInvalidEncryptedContent {
					invalidEncryptedTracker.record(failedMsg)
				}
			}
			requestScopedCapacity := isOpenAIUpstreamCapacityShedEvent(upstreamMessage)
			grokModerationRefusal = IsGrokModerationRefusalFailure(account.Platform, upstreamMessage, nil)
			if grokModerationRefusal {
				shouldFailover = false
			}
			nonBillableUpstreamError = !cyberHit && !grokModerationRefusal
			if account.Platform == PlatformGrok && eventType == "error" && !grokModerationRefusal {
				// A recognized safety event without a protocol HTTP status stays
				// terminal, but cannot trigger a fee or permanent conversation block.
				if grokModerationRefusalProtocolStatus(upstreamMessage) == 0 &&
					isGrokContentPolicyRejection(http.StatusForbidden, upstreamMessage) {
					shouldFailover = false
				} else {
					shouldFailover = s.shouldFailoverGrokUpstreamError(statusCode, upstreamMessage)
					s.handleGrokAccountUpstreamError(ctx, account, statusCode, resp.Header, upstreamMessage)
				}
			}
			if !wroteDownstream && shouldFailover && (turn == 1 || statusCode == http.StatusTooManyRequests) {
				if account.Platform == PlatformGrok {
					return nil, newOpenAIUpstreamFailoverError(statusCode, resp.Header, upstreamMessage, errMessage, false)
				}
				return nil, s.newOpenAIStreamFailoverErrorWithModel(c, account, true, resp.Header.Get("x-request-id"), upstreamMessage, errMessage, mappedModel, resp.Header)
			}
			if account.Platform != PlatformGrok && !failureAccountSideEffectsApplied {
				if eventType == "response.failed" || (!officialOpenAIResponses && shouldFailover && !requestScopedCapacity) {
					failureAccountSideEffectsApplied = s.handleOpenAIWSFailureAccountSideEffects(ctx, account, mappedModel, resp.Header, upstreamMessage)
				}
			}
			if wroteDownstream && requestScopedCapacity && !capacityFailoverSuppressedLogged {
				logOpenAICapacityFailoverSuppressed(ctx, account, "ws_http_bridge", resp.Header.Get("x-request-id"), eventType)
				capacityFailoverSuppressedLogged = true
			}
			if grokModerationRefusal {
				upstreamEventErr = fmt.Errorf("%s %s", grokContentPolicyRejectionPrefix, errMessage)
			} else if eventType == "error" && !officialOpenAIResponses {
				upstreamEventErr = errors.New(errMessage)
			} else if eventType == "error" {
				bareErrorPending = true
				bareErrorPayload = append(bareErrorPayload[:0], upstreamMessage...)
				bareErrorMessage = errMessage
				suppressClientMessage = true
			} else {
				bareErrorPending = false
			}
		}

		// 客户端写出副本改写容量降载码：Codex 对 error/response.failed 中的
		// server_is_overloaded / slow_down 判致命并终止会话，改写后走客户端内置
		// 重试。账号状态与终止事件判定（下方 handleOpenAIWSTerminalTransientFailure）
		// 仍使用未改写的 upstreamMessage。
		clientMessage := upstreamMessage
		if eventType == "error" || eventType == "response.failed" || failedTerminal {
			if IsUpstreamFinancialError(0, clientMessage) {
				redactType := eventType
				if redactType != "error" {
					redactType = "response.failed"
				}
				clientMessage = redactUpstreamFinancialEvent(clientMessage, redactType)
			} else if rewritten, changed := sanitizeOpenAICapacityShedErrorCodeForClient(clientMessage); changed {
				clientMessage = rewritten
			}
			if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(clientMessage); changed {
				clientMessage = stripped
			}
			if ContextShouldRedactUpstreamErrors(c) || clientprivacy.HasVendorPromoBytes(clientMessage) {
				clientMessage = clientprivacy.JSON(clientMessage)
			}
		}
		if !clientDisconnected && !suppressClientMessage {
			stageBeforeSemanticOutput := turn == 1 && account.Platform == PlatformOpenAI && !wroteDownstream
			commitStagedMessages := !stageBeforeSemanticOutput ||
				openAIStreamDataStartsClientOutput(string(clientMessage), eventType) ||
				isOpenAIWSTerminalEvent(eventType)
			if stageBeforeSemanticOutput && !commitStagedMessages {
				if pendingClientMessageBytes+int64(len(clientMessage)) > openAIFirstOutputStageMaxBytes {
					return nil, s.newOpenAIStreamFailoverError(
						c,
						account,
						true,
						resp.Header.Get("x-request-id"),
						nil,
						"OpenAI WS HTTP bridge first-output staging limit exceeded",
						resp.Header,
					)
				}
				pendingClientMessages = append(pendingClientMessages, append([]byte(nil), clientMessage...))
				pendingClientMessageBytes += int64(len(clientMessage))
			} else {
				messages := append(pendingClientMessages, clientMessage)
				pendingClientMessages = nil
				pendingClientMessageBytes = 0
				for _, message := range messages {
					if err := writeClientMessage(message); err != nil {
						if isOpenAIWSClientDisconnectError(err) {
							clientDisconnected = true
							closeStatus, closeReason := summarizeOpenAIWSReadCloseError(err)
							logOpenAIWSModeInfo(
								"ingress_ws_http_bridge_client_disconnected account_id=%d turn=%d close_status=%s close_reason=%s",
								account.ID,
								turn,
								closeStatus,
								truncateOpenAIWSLogValue(closeReason, openAIWSHeaderValueMaxLen),
							)
							break
						}
						writeErr := wrapOpenAIWSIngressTurnError(
							"write_client",
							fmt.Errorf("write client websocket event: %w", err),
							wroteDownstream,
						)
						if grokModerationRefusal {
							// A client write failure must not erase the upstream refusal
							// consumed by the billing and session-blocking hooks.
							return resultWithUsage(), errors.Join(upstreamEventErr, writeErr)
						}
						return nil, writeErr
					}
					wroteDownstream = true
				}
			}
		}
		if !clientDisconnected && !suppressClientMessage {
			markOpenAIWSClientVisibleFailure(c, eventType, upstreamMessage)
		}
		if streamBalanceGuard != nil {
			if n := responsesSSEDataOutputBytes(eventType, upstreamMessage); n > 0 {
				if topUpErr := streamBalanceGuard.ObserveStreamingOutput(guardCtx, n); topUpErr != nil {
					s.reportOpenAIStreamOutputHoldTopUpFailure(c, account, "OpenAI WS HTTP bridge", topUpErr)
					_ = resp.Body.Close()
					nonBillableUpstreamError = false
					result := resultWithUsage()
					applyIncompleteOpenAIWSTurnUsage(account, &result.Usage, turnOutput.Tokens(), body, incompleteOpenAIWSTurn{
						mode:       "http_bridge",
						model:      mappedModel,
						responseID: responseID,
					})
					return result, wrapStreamOutputHoldTopUpFailure(topUpErr)
				}
			}
		}

		if upstreamEventErr != nil {
			return resultWithUsage(), upstreamEventErr
		}
		if clientDisconnected && !isOpenAIWSTerminalEvent(eventType) {
			// The client left in the middle of the turn and nobody will read the rest of the
			// stream: end the upstream request now instead of draining it, and bill what the
			// upstream had produced from an estimate.
			_ = resp.Body.Close()
			result := resultWithUsage()
			if !bareErrorPending || turnOutput.HasOutput() {
				result.NonBillableUpstreamError = false
			}
			applyIncompleteOpenAIWSTurnUsage(account, &result.Usage, turnOutput.Tokens(), body, incompleteOpenAIWSTurn{
				mode:       "http_bridge",
				model:      mappedModel,
				responseID: responseID,
			})
			return result, nil
		}
		if isOpenAIWSTerminalEvent(eventType) && !bareErrorPending {
			if eventType == "response.failed" {
				upstreamTerminalEvent = "response.failed"
			} else {
				upstreamTerminalEvent = s.handleOpenAIWSTerminalTransientFailure(ctx, account, mappedModel, resp.Header, upstreamMessage)
			}
			terminalEventCount++
			firstTokenMsValue := -1
			if firstTokenMs != nil {
				firstTokenMsValue = *firstTokenMs
			}
			logOpenAIWSModeInfo(
				"ingress_ws_http_bridge_turn_completed account_id=%d turn=%d response_id=%s payload_bytes=%d duration_ms=%d events=%d token_events=%d terminal_events=%d first_event=%s last_event=%s first_token_ms=%d client_disconnected=%v",
				account.ID,
				turn,
				truncateOpenAIWSLogValue(responseID, openAIWSIDValueMaxLen),
				payloadBytes,
				time.Since(turnStart).Milliseconds(),
				eventCount,
				tokenEventCount,
				terminalEventCount,
				truncateOpenAIWSLogValue(firstEventType, openAIWSLogValueMaxLen),
				truncateOpenAIWSLogValue(lastEventType, openAIWSLogValueMaxLen),
				firstTokenMsValue,
				clientDisconnected,
			)
			return resultWithUsage(), nil
		}
	}
	if err := scanner.Err(); errors.Is(err, errOpenAIUpstreamWaitLimit) {
		result := resultWithUsage()
		result.NonBillableUpstreamError = true
		if writeErr := writeClientMessage(buildOpenAIWSHTTPBridgeErrorEvent(http.StatusGatewayTimeout, "Upstream did not respond in time")); writeErr != nil {
			return result, errors.Join(openAIStreamSilenceError(err), writeErr)
		}
		return result, openAIStreamSilenceError(err)
	}
	if bareErrorPending {
		if finalizeErr := finalizeBareError(); finalizeErr != nil {
			return resultWithUsage(), finalizeErr
		}
		if scanErr := scanner.Err(); scanErr != nil {
			return resultWithUsage(), fmt.Errorf("read upstream http bridge stream after error event: %w", scanErr)
		}
		return resultWithUsage(), errors.New(bareErrorMessage)
	}
	if clientDisconnected || openAIClientErr(bridgeClientCtx) != nil {
		clientDisconnected = true
		result := resultWithUsage()
		applyIncompleteOpenAIWSTurnUsage(account, &result.Usage, turnOutput.Tokens(), body, incompleteOpenAIWSTurn{
			mode:       "http_bridge",
			model:      mappedModel,
			responseID: responseID,
		})
		return result, nil
	}
	if err := scanner.Err(); err != nil {
		streamErr := fmt.Errorf("read upstream http bridge stream: %w", normalizeNonClientCancelError(err))
		if turn == 1 && !wroteDownstream {
			return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, streamErr, true)
		}
		return resultWithUsage(), streamErr
	}
	terminalErr := errors.New("upstream http bridge stream ended before terminal event")
	if sawDone {
		terminalErr = errors.New("upstream http bridge stream sent [DONE] before terminal event")
	}
	if turn == 1 && !wroteDownstream {
		return nil, s.handleOpenAIUpstreamTransportError(ctx, c, account, terminalErr, true)
	}
	return resultWithUsage(), terminalErr
}

func resolveGrokWSCacheIdentity(c *gin.Context, account *Account, seedPayload, currentPayload []byte, originalModel string) (string, error) {
	// Same exclusions as resolveGrokCacheIdentity. Do not reparse and
	// normalize the conversation seed when cache routing is inapplicable.
	if getAPIKeyIDFromContext(c) <= 0 || isOpenAIResponsesCompactPath(c) {
		return "", nil
	}
	body, err := prepareOpenAIWSHTTPBridgeBody(account, seedPayload)
	if err != nil {
		return "", err
	}
	upstreamModel := resolveGrokWSUpstreamModel(account, currentPayload, originalModel)
	body, err = patchGrokResponsesBody(body, upstreamModel)
	if err != nil {
		return "", err
	}
	return resolveGrokCacheIdentity(c, body, "", upstreamModel), nil
}

func resolveGrokWSUpstreamModel(account *Account, body []byte, originalModel string) string {
	upstreamModel := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	originalModel = strings.TrimSpace(originalModel)
	// Shared ingress has already applied channel and account mappings when the
	// body model differs from the client-facing model. Only resolve from the
	// original model when the body still carries that original value.
	if account != nil && originalModel != "" && (upstreamModel == "" || upstreamModel == originalModel) {
		if mappedModel := normalizeOpenAIModelForUpstream(account, account.mappedModelForRequest(originalModel)); mappedModel != "" {
			upstreamModel = mappedModel
		}
	}
	if upstreamModel == "" {
		upstreamModel = grokDefaultResponsesModel
	}
	return upstreamModel
}
