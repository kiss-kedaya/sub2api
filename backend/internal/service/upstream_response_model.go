package service

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	upstreamResponseModelObserverContextKey = "upstream_response_model_observer"
	upstreamResponseModelMaxLength          = 200
	upstreamResponseMessageIDMaxLength      = 128
)

// upstreamResponseModelObserver tracks one forwarding attempt (or one WS turn).
// A terminal declaration wins over an earlier declaration; otherwise the first
// declaration is retained. Observation never affects the forwarding path.
//
// Billing normally ignores the observed model as well; the only exception is a
// channel explicitly configured with billing_model_source = response_model,
// where a conflict flag makes billing fall back to the baseline model
// (see responseModelBillingDeclaration).
//
// The same observer also records the service tier the upstream reports having
// used (OpenAI service_tier, Anthropic usage.speed). The observed tier stays
// separate from the final outbound request tier until usage recording resolves
// the billable tier for the selected credential protocol.
type upstreamResponseModelObserver struct {
	first    string
	terminal string
	conflict bool

	// firstTier holds the first non-terminal tier declaration; it is discarded
	// when later non-terminal declarations disagree. terminalTier comes from a
	// terminal event and always wins.
	firstTier         string
	firstTierConflict bool
	terminalTier      string

	// messageID captures the first Anthropic response message id (e.g. msg_...)
	// observed in either a non-streaming body or an SSE message_start payload.
	messageID string
}

func (o *upstreamResponseModelObserver) Observe(model string, terminal bool) {
	if o == nil || model == "" {
		return
	}
	if !terminal && o.terminal == "" && o.first != "" && model == o.first {
		return
	}
	model = normalizeObservedUpstreamResponseModel(model)
	if model == "" {
		return
	}
	current := o.Model()
	if current != "" && !strings.EqualFold(current, model) {
		o.conflict = true
	}
	if terminal {
		o.terminal = strings.Clone(model)
		return
	}
	if o.first == "" {
		o.first = strings.Clone(model)
	}
}

func normalizeObservedUpstreamResponseModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || len(model) <= upstreamResponseModelMaxLength {
		return model
	}
	runes := []rune(model)
	if len(runes) > upstreamResponseModelMaxLength {
		model = string(runes[:upstreamResponseModelMaxLength])
	}
	return model
}

// openAIEventMayDeclareResponseModel reports whether an OpenAI SSE event type
// can carry a response.model / model declaration. High-frequency Responses API
// delta/item/part events never carry a Response envelope and skip gjson scans.
func openAIEventMayDeclareResponseModel(eventType string) bool {
	if eventType == "" {
		return true
	}
	if strings.HasPrefix(eventType, "response.") {
		switch eventType {
		case "response.created", "response.in_progress", "response.queued",
			"response.completed", "response.done", "response.failed",
			"response.incomplete", "response.cancelled", "response.canceled":
			return true
		default:
			return false
		}
	}
	return true
}

func (o *upstreamResponseModelObserver) ObserveOpenAI(payload []byte, eventType string) {
	if o == nil {
		return
	}
	trimmedEventType := strings.TrimSpace(eventType)
	if !openAIEventMayDeclareResponseModel(trimmedEventType) {
		return
	}
	model := firstValidTrimmedGJSONString(payload, "response.model", "model")
	terminal := isUpstreamResponseModelTerminalEvent(trimmedEventType)
	o.Observe(model, terminal)
	// Every payload that declares a service tier also declares a model, so
	// model-free delta frames skip the extra lookups entirely.
	if model == "" {
		return
	}
	// Non-terminal Responses API events echo the requested tier rather than the
	// tier actually used. Only terminal events and untyped payloads (chat
	// completions chunks, non-streaming bodies) report the processing tier.
	if !terminal && trimmedEventType != "" {
		return
	}
	tier := normalizeObservedOpenAIServiceTier(firstValidTrimmedGJSONString(payload, "response.service_tier", "service_tier"))
	o.ObserveServiceTier(tier, terminal)
}

func (o *upstreamResponseModelObserver) ObserveOpenAIFrame(frame openAISSEDataFrame) {
	if o == nil || !frame.validJSON || !openAIEventMayDeclareResponseModel(frame.eventType) {
		return
	}
	model := firstTrimmedGJSONResultString(frame.root, "response.model", "model")
	terminal := isUpstreamResponseModelTerminalEvent(frame.eventType)
	o.Observe(model, terminal)
	// Every payload that declares a service tier also declares a model, so
	// model-free delta frames skip the extra lookups entirely.
	if model == "" {
		return
	}
	// Non-terminal Responses API events echo the requested tier rather than the
	// tier actually used. Only terminal events and untyped payloads (chat
	// completions chunks, non-streaming bodies) report the processing tier.
	if !terminal && frame.eventType != "" {
		return
	}
	tier := normalizeObservedOpenAIServiceTier(firstTrimmedGJSONResultString(frame.root, "response.service_tier", "service_tier"))
	o.ObserveServiceTier(tier, terminal)
}

func (o *upstreamResponseModelObserver) ObserveAnthropic(payload []byte) {
	model := firstValidTrimmedGJSONString(payload, "message.model", "model")
	o.Observe(model, false)
	// usage.speed and message.id travel with the message object (message_start
	// in streams, the top-level body otherwise), i.e. only in payloads that
	// declare a model, keeping delta frames free of extra lookups.
	// firstValidTrimmedGJSONString already ran gjson.ValidBytes(payload) once
	// model != "", so follow-up lookups reuse the validated payload directly.
	if model == "" {
		return
	}
	if o != nil && o.messageID == "" {
		o.ObserveMessageID(firstTrimmedGJSONBytesString(payload, "message.id", "id"))
	}
	tier := normalizeObservedAnthropicSpeed(firstTrimmedGJSONBytesString(payload, "message.usage.speed", "usage.speed"))
	o.ObserveServiceTier(tier, false)
}

// ObserveMessageID records the first non-empty Anthropic response message id,
// making an owned copy truncated to 128 runes so backing response buffers can
// be reclaimed immediately.
func (o *upstreamResponseModelObserver) ObserveMessageID(id string) {
	if o == nil || o.messageID != "" {
		return
	}
	id = normalizeUsageTraceID(id)
	if id == "" {
		return
	}
	o.messageID = id
}

func (o *upstreamResponseModelObserver) MessageID() string {
	if o == nil {
		return ""
	}
	return o.messageID
}

func normalizeUsageTraceID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > upstreamResponseMessageIDMaxLength {
		runes := []rune(trimmed)
		if len(runes) > upstreamResponseMessageIDMaxLength {
			trimmed = string(runes[:upstreamResponseMessageIDMaxLength])
		}
	}
	return strings.Clone(trimmed)
}

// ObserveServiceTier records a tier declared by the upstream response. A
// terminal declaration always wins; non-terminal declarations are only trusted
// when they agree with each other.
func (o *upstreamResponseModelObserver) ObserveServiceTier(tier string, terminal bool) {
	if o == nil || tier == "" {
		return
	}
	if terminal {
		o.terminalTier = tier
		return
	}
	if o.firstTier == "" {
		o.firstTier = tier
		return
	}
	if o.firstTier != tier {
		o.firstTierConflict = true
	}
}

// ServiceTier returns the tier the upstream reports having used, or "" when the
// response never declared one unambiguously.
func (o *upstreamResponseModelObserver) ServiceTier() string {
	if o == nil {
		return ""
	}
	if o.terminalTier != "" {
		return o.terminalTier
	}
	if o.firstTierConflict {
		return ""
	}
	return o.firstTier
}

// normalizeObservedOpenAIServiceTier maps a tier reported by an OpenAI response
// onto the billing vocabulary. "auto" never describes a processing tier and
// unknown values are ignored rather than guessed at.
func normalizeObservedOpenAIServiceTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "priority", "fast":
		return OpenAIFastTierPriority
	case "default":
		return "default"
	case "flex":
		return "flex"
	case "scale":
		return "scale"
	default:
		return ""
	}
}

// normalizeObservedAnthropicSpeed maps Anthropic usage.speed onto the billing
// vocabulary: "fast" is the billable fast-mode tier, "standard" the base rate.
func normalizeObservedAnthropicSpeed(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "fast":
		return "fast"
	case "standard":
		return "standard"
	default:
		return ""
	}
}

func (o *upstreamResponseModelObserver) ObserveGemini(payload []byte) {
	model := firstValidTrimmedGJSONString(
		payload,
		"modelVersion",
		"response.modelVersion",
		"response.response.modelVersion",
	)
	// Gemini streaming has no universal terminal event carrying modelVersion;
	// treating each declaration as terminal retains the latest chunk.
	o.Observe(model, true)
}

func (o *upstreamResponseModelObserver) Model() string {
	if o == nil {
		return ""
	}
	if o.terminal != "" {
		return o.terminal
	}
	return o.first
}

func (o *upstreamResponseModelObserver) Conflict() bool {
	return o != nil && o.conflict
}

func beginUpstreamResponseModelObservation(c *gin.Context) *upstreamResponseModelObserver {
	observer := &upstreamResponseModelObserver{}
	if c != nil {
		c.Set(upstreamResponseModelObserverContextKey, observer)
	}
	return observer
}

func upstreamResponseModelObserverFromContext(c *gin.Context) *upstreamResponseModelObserver {
	if c == nil {
		return nil
	}
	value, ok := c.Get(upstreamResponseModelObserverContextKey)
	if !ok {
		return nil
	}
	observer, _ := value.(*upstreamResponseModelObserver)
	return observer
}

func observedUpstreamResponseModel(c *gin.Context) string {
	return upstreamResponseModelObserverFromContext(c).Model()
}

func observedUpstreamResponseModelConflict(c *gin.Context) bool {
	return upstreamResponseModelObserverFromContext(c).Conflict()
}

func observedUpstreamResponseServiceTier(c *gin.Context) string {
	return upstreamResponseModelObserverFromContext(c).ServiceTier()
}

func observedUpstreamResponseMessageID(c *gin.Context) string {
	return upstreamResponseModelObserverFromContext(c).MessageID()
}

// resolvedOpenAIUpstreamServiceTierFromObserver preserves the final outbound
// request tier. The observed response tier remains separate on
// OpenAIForwardResult.UpstreamResponseServiceTier and is reconciled once, at
// usage time, where the account protocol is available. In particular, the
// private ChatGPT Codex backend commonly reports default even for effective
// Fast turns, while public API response tiers remain authoritative.
func resolvedOpenAIUpstreamServiceTierFromObserver(_ *upstreamResponseModelObserver, outboundBodyTier *string) *string {
	return outboundBodyTier
}

func resolvedOpenAIUpstreamServiceTier(c *gin.Context, outboundBodyTier *string) *string {
	return resolvedOpenAIUpstreamServiceTierFromObserver(upstreamResponseModelObserverFromContext(c), outboundBodyTier)
}

func observeOpenAISSEBody(observer *upstreamResponseModelObserver, body string) {
	if observer == nil || strings.TrimSpace(body) == "" {
		return
	}
	forEachOpenAISSEFrame(body, func(eventType string, payload []byte) {
		observer.ObserveOpenAI(payload, eventType)
	})
}

func firstTrimmedGJSONBytesString(payload []byte, paths ...string) string {
	if len(payload) == 0 {
		return ""
	}
	for _, path := range paths {
		if !jsonPathMayExistBytes(payload, path) {
			continue
		}
		value := gjson.GetBytes(payload, path)
		if !value.Exists() || value.Type != gjson.String {
			continue
		}
		if text := strings.TrimSpace(value.String()); text != "" {
			return text
		}
	}
	return ""
}

func firstValidTrimmedGJSONString(payload []byte, paths ...string) string {
	if text := firstTrimmedGJSONBytesString(payload, paths...); text != "" {
		// Validate only after finding a candidate. This avoids a full validation
		// pass on the common model-free delta path while still rejecting malformed
		// payloads that appear to declare a value.
		if !gjson.ValidBytes(payload) {
			return ""
		}
		return text
	}
	return ""
}

func firstTrimmedGJSONResultString(root gjson.Result, paths ...string) string {
	for _, path := range paths {
		if !jsonPathMayExist(root.Raw, path) {
			continue
		}
		value := root.Get(path)
		if !value.Exists() || value.Type != gjson.String {
			continue
		}
		if text := strings.TrimSpace(value.String()); text != "" {
			return text
		}
	}
	return ""
}

func isUpstreamResponseModelTerminalEvent(eventType string) bool {
	switch strings.TrimSpace(eventType) {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func upstreamModelMismatch(sentModel, responseModel string) *bool {
	responseModel = strings.TrimSpace(responseModel)
	if responseModel == "" {
		return nil
	}
	sentModel = strings.TrimSpace(sentModel)
	mismatch := sentModel == "" || !upstreamModelsMatchForAudit(sentModel, responseModel)
	return &mismatch
}

func upstreamModelsMatchForAudit(sentModel, responseModel string) bool {
	if strings.EqualFold(sentModel, responseModel) {
		return true
	}
	sentNorm := strings.ToLower(NormalizeModelNameDashes(sentModel))
	respNorm := strings.ToLower(NormalizeModelNameDashes(responseModel))
	if sentNorm != "" && sentNorm == respNorm {
		return true
	}
	// Strip vendor-only DeepSeek namespace prefixes (e.g. "deepseek-ai/DeepSeek-V3.2" vs "deepseek-v3.2")
	// after case and dash normalization so DeepSeek relays do not generate false mismatch noise.
	if stripDeepSeekVendorPrefix(sentNorm) != "" && stripDeepSeekVendorPrefix(sentNorm) == stripDeepSeekVendorPrefix(respNorm) {
		return true
	}

	// xAI reports the runtime build ID for these supported public aliases.
	// Canonicalize only for mismatch auditing; keep the raw response model for
	// observability and for the separate response-model billing safeguards.
	sentGrokModel := canonicalGrokBuildRuntimeModel(sentModel)
	return sentGrokModel != "" && sentGrokModel == canonicalGrokBuildRuntimeModel(responseModel)
}

func stripDeepSeekVendorPrefix(lowerModel string) string {
	lowerModel = strings.TrimSpace(lowerModel)
	if lowerModel == "" {
		return ""
	}
	for _, prefix := range []string{"deepseek-ai/", "deepseek/"} {
		if strings.HasPrefix(lowerModel, prefix) {
			trimmed := strings.TrimPrefix(lowerModel, prefix)
			if strings.HasPrefix(trimmed, "deepseek") {
				return trimmed
			}
			return ""
		}
	}
	if strings.HasPrefix(lowerModel, "deepseek") {
		return lowerModel
	}
	return ""
}

func canonicalGrokBuildRuntimeModel(model string) string {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "grok-4.5", "grok-4.5-latest", "grok-4.5-build":
		return "grok-4.5-build"
	case "grok-4.6", "grok-4.6-latest", "grok-4.6-build":
		return "grok-4.6-build"
	case "grok-4.7", "grok-4.7-latest", "grok-4.7-build":
		return "grok-4.7-build"
	default:
		return ""
	}
}

func upstreamSentModel(requestedModel, upstreamModel string) string {
	sentModel := strings.TrimSpace(upstreamModel)
	if sentModel == "" {
		sentModel = strings.TrimSpace(requestedModel)
	}
	return sentModel
}
