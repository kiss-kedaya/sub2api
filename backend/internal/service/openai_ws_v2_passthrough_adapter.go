package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

type openAIWSClientFrameConn struct {
	conn                 GatewayClientWebSocket
	controlCtx           context.Context
	interTurnIdleTimeout time.Duration
	interTurnStarted     chan struct{}
	waitingForNextTurn   atomic.Bool
	// The relay observes upstream payloads, while clients must keep seeing the
	// model identifier they supplied for the current turn.
	restoreResponseModel func([]byte) []byte
	restoreToolNames     func([]byte) []byte
}

// openAIWSPassthroughImageTracker tracks image_generation_call outputs per WS
// passthrough turn and across the full connection so BillingModeImage turns
// never under-bill as zero images.
type openAIWSPassthroughImageTracker struct {
	mu         sync.Mutex
	turn       *openAIImageOutputCounter
	totalCount int
	totalSizes []string
}

func newOpenAIWSPassthroughImageTracker() *openAIWSPassthroughImageTracker {
	return &openAIWSPassthroughImageTracker{
		turn: newOpenAIImageOutputCounter(),
	}
}

func (t *openAIWSPassthroughImageTracker) Observe(msgType coderws.MessageType, payload []byte) {
	if t == nil || msgType != coderws.MessageText || len(payload) == 0 {
		return
	}
	t.mu.Lock()
	t.turn.AddSSEData(payload)
	t.mu.Unlock()
}

func (t *openAIWSPassthroughImageTracker) CompleteTurn() (int, []string) {
	if t == nil {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	count := t.turn.Count()
	sizes := t.turn.Sizes()
	if count > 0 {
		t.totalCount += count
		t.totalSizes = append(t.totalSizes, sizes...)
	}
	t.turn = newOpenAIImageOutputCounter()
	return count, sizes
}

func (t *openAIWSPassthroughImageTracker) Finish() (int, []string) {
	if t == nil {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	finalCount := t.totalCount + t.turn.Count()
	var finalSizes []string
	if len(t.totalSizes) > 0 {
		finalSizes = append(finalSizes, t.totalSizes...)
	}
	if rem := t.turn.Sizes(); len(rem) > 0 {
		finalSizes = append(finalSizes, rem...)
	}
	return finalCount, finalSizes
}

// openAIWSPolicyEnforcingFrameConn wraps a client-side FrameConn and runs
// every client→upstream frame through the OpenAI Fast Policy. It is the
// passthrough-relay equivalent of the parseClientPayload integration in the
// ingress session path. filter returns:
//   - newPayload, nil, nil: forward the (possibly mutated) payload
//   - _, *OpenAIFastBlockedError, nil: block — the wrapper sends an error
//     event via onBlock and surfaces a transport-level error so the relay
//     stops reading from the client.
//   - _, _, err: a transport error other than block.
type openAIWSPolicyEnforcingFrameConn struct {
	inner   openaiwsv2.FrameConn
	filter  func(msgType coderws.MessageType, payload []byte) ([]byte, *OpenAIFastBlockedError, error)
	onBlock func(blocked *OpenAIFastBlockedError)
}

var _ openaiwsv2.FrameConn = (*openAIWSPolicyEnforcingFrameConn)(nil)

func (c *openAIWSPolicyEnforcingFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.inner == nil {
		return coderws.MessageText, nil, errOpenAIWSConnClosed
	}
	msgType, payload, err := c.inner.ReadFrame(ctx)
	if err != nil {
		return msgType, payload, err
	}
	if c.filter == nil {
		return msgType, payload, nil
	}
	updated, blocked, filterErr := c.filter(msgType, payload)
	if filterErr != nil {
		return msgType, payload, filterErr
	}
	if blocked != nil {
		if c.onBlock != nil {
			c.onBlock(blocked)
		}
		return msgType, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, blocked.Message, blocked)
	}
	return msgType, updated, nil
}

func (c *openAIWSPolicyEnforcingFrameConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.inner == nil {
		return errOpenAIWSConnClosed
	}
	return c.inner.WriteFrame(ctx, msgType, payload)
}

func (c *openAIWSPolicyEnforcingFrameConn) Close() error {
	if c == nil || c.inner == nil {
		return nil
	}
	return c.inner.Close()
}

// openAIWSPassthroughPolicyModelForFrame returns the model actually forwarded
// by a passthrough WS frame. Passthrough only replaces authentication, so an
// account's ordinary model_mapping and Codex aliases must not rewrite it.
func openAIWSPassthroughPolicyModelForFrame(account *Account, payload []byte) string {
	if account == nil || len(payload) == 0 {
		return ""
	}
	original := strings.TrimSpace(gjson.GetBytes(payload, "model").String())
	if original == "" {
		return ""
	}
	return original
}

// openAIWSPassthroughPolicyModelFromSessionFrame returns the upstream model
// derived from a session.update frame's session.model field. Returns "" when
// the frame is not a session.update event or carries no session.model. Used
// by the per-frame policy filter (client→upstream direction) to keep
// captured session model in sync with the session-level model the client may
// rotate mid-session.
//
// Realtime / Responses WS lets the client change the session model after
// the WS handshake via:
//
//	{"type":"session.update","session":{"model":"gpt-5.5", ...}}
//
// If we only capture the model from the very first frame, a client can ship
// gpt-4o on the first response.create (whitelisted as pass), then
// session.update to gpt-5.5, then send response.create without "model" so
// the per-frame resolver returns "" and a stale captured session model falls
// back to gpt-4o — defeating the gpt-5.5 fast-policy filter.
func openAIWSPassthroughPolicyModelFromSessionFrame(account *Account, payload []byte) string {
	if account == nil || len(payload) == 0 {
		return ""
	}
	frameType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
	if frameType != "session.update" {
		return ""
	}
	original := strings.TrimSpace(gjson.GetBytes(payload, "session.model").String())
	if original == "" {
		return ""
	}
	return original
}

type openAIWSPassthroughUsageMeta struct {
	serviceTier              atomic.Pointer[string]
	reasoningEffort          atomic.Pointer[string]
	requestedReasoningEffort atomic.Pointer[string]
	requestModel             atomic.Pointer[string]
	upstreamModel            atomic.Pointer[string]
	responseSessionModel     atomic.Pointer[string]

	// 仅在 client->upstream filter goroutine 中读写；Load 侧通过上方原子指针同步。
	sessionRequestModel string
}

func newOpenAIWSPassthroughUsageMeta(initialRequestModel string, firstFrame []byte) *openAIWSPassthroughUsageMeta {
	meta := &openAIWSPassthroughUsageMeta{
		sessionRequestModel: strings.TrimSpace(initialRequestModel),
	}
	if meta.sessionRequestModel == "" {
		meta.sessionRequestModel = openAIWSPassthroughRequestModelForFrame(firstFrame)
	}
	meta.responseSessionModel.Store(openAIWSTrimmedStringPtr(meta.sessionRequestModel))
	return meta
}

func (m *openAIWSPassthroughUsageMeta) initFromFirstFrame(policyOutput []byte, mappedModel string) {
	if m == nil {
		return
	}
	m.serviceTier.Store(extractOpenAIServiceTierFromBody(nil, policyOutput))
	m.reasoningEffort.Store(extractOpenAIReasoningEffortFromBody(nil, policyOutput, mappedModel, m.sessionRequestModel))
	m.storeTurnModels(m.sessionRequestModel, policyOutput)
}

func (m *openAIWSPassthroughUsageMeta) captureRequestedReasoningEffort(originalBody []byte, effectiveTargetModel string, clientModelCandidates ...string) {
	if m == nil {
		return
	}
	clientModel := firstNonEmpty(append(clientModelCandidates, m.sessionRequestModel)...)
	m.requestedReasoningEffort.Store(ResolveRequestedReasoningEffort(originalBody, clientModel, effectiveTargetModel))
}

func (m *openAIWSPassthroughUsageMeta) updateSessionRequestModel(payload []byte) {
	if m == nil {
		return
	}
	if model := openAIWSPassthroughRequestModelFromSessionFrame(payload); model != "" {
		m.sessionRequestModel = model
		m.responseSessionModel.Store(openAIWSTrimmedStringPtr(model))
	}
}

func (m *openAIWSPassthroughUsageMeta) clientResponseModel(payload []byte) string {
	eventType := gjson.GetBytes(payload, "type").Str
	if m != nil && (eventType == "session.created" || eventType == "session.updated") {
		if model := m.responseSessionModel.Load(); model != nil {
			return *model
		}
	}
	model, _ := m.turnModels("")
	return model
}

func (m *openAIWSPassthroughUsageMeta) requestModelForFrame(payload []byte) string {
	if m == nil {
		return openAIWSPassthroughRequestModelForFrame(payload)
	}
	if model := openAIWSPassthroughRequestModelForFrame(payload); model != "" {
		return model
	}
	return m.sessionRequestModel
}

func (m *openAIWSPassthroughUsageMeta) updateFromResponseCreate(policyOutput []byte, mappedModel string, requestModelForFrame string) {
	if m == nil {
		return
	}
	m.serviceTier.Store(extractOpenAIServiceTierFromBody(nil, policyOutput))
	m.reasoningEffort.Store(extractOpenAIReasoningEffortFromBody(nil, policyOutput, mappedModel, requestModelForFrame))
	m.storeTurnModels(requestModelForFrame, policyOutput)
}

func (m *openAIWSPassthroughUsageMeta) storeTurnModels(requestModel string, upstreamPayload []byte) {
	if m == nil {
		return
	}
	requestModel = strings.TrimSpace(requestModel)
	upstreamModel := strings.TrimSpace(gjson.GetBytes(upstreamPayload, "model").String())
	if upstreamModel == "" {
		upstreamModel = requestModel
	}
	m.requestModel.Store(openAIWSTrimmedStringPtr(requestModel))
	m.upstreamModel.Store(openAIWSTrimmedStringPtr(upstreamModel))
}

func (m *openAIWSPassthroughUsageMeta) turnModels(fallback string) (string, string) {
	requestModel := strings.TrimSpace(fallback)
	upstreamModel := requestModel
	if m == nil {
		return requestModel, upstreamModel
	}
	if current := m.requestModel.Load(); current != nil && strings.TrimSpace(*current) != "" {
		requestModel = strings.TrimSpace(*current)
	}
	if current := m.upstreamModel.Load(); current != nil && strings.TrimSpace(*current) != "" {
		upstreamModel = strings.TrimSpace(*current)
	}
	return requestModel, upstreamModel
}

func openAIWSTrimmedStringPtr(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func openAIWSDifferentModel(requestModel, upstreamModel string) string {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" || upstreamModel == strings.TrimSpace(requestModel) {
		return ""
	}
	return upstreamModel
}

func openAIWSPassthroughRequestModelForFrame(payload []byte) string {
	if len(payload) == 0 || strings.TrimSpace(gjson.GetBytes(payload, "type").String()) != "response.create" {
		return ""
	}
	return strings.TrimSpace(gjson.GetBytes(payload, "model").String())
}

func openAIWSPassthroughRequestModelFromSessionFrame(payload []byte) string {
	if len(payload) == 0 || strings.TrimSpace(gjson.GetBytes(payload, "type").String()) != "session.update" {
		return ""
	}
	return strings.TrimSpace(gjson.GetBytes(payload, "session.model").String())
}

func openAIWSConflictingPassthroughFrameField(payload []byte) (string, bool) {
	if field, conflict := requestmodel.ConflictingWSBillingField(payload); conflict {
		return field, true
	}
	if requestmodel.ConflictingModelCandidates(requestmodel.FromBodyCandidates("", "application/json", payload)) {
		return "model", true
	}
	return "", false
}

func openAIWSDuplicateFrameCloseError(field string) error {
	if field == "model" {
		return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, ErrDuplicateModelField.Error(), ErrDuplicateModelField)
	}
	return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("request payload declares field %.64q more than once", field), nil)
}

func isAllowedOpenAIWSPassthroughControlFrameType(eventType string) bool {
	switch eventType {
	case "session.update",
		"transcription_session.update",
		"response.cancel",
		"conversation.item.create",
		"conversation.item.truncate",
		"conversation.item.delete",
		"conversation.item.retrieve",
		"input_audio_buffer.append",
		"input_audio_buffer.commit",
		"input_audio_buffer.clear",
		"output_audio_buffer.clear":
		return true
	default:
		return false
	}
}

const openaiWSV2PassthroughModeFields = "ws_mode=passthrough ws_router=v2"

var errOpenAIWSPassthroughFirstOutputTimeout = errors.New("openai websocket passthrough first output timeout")
var errOpenAIWSPassthroughActiveTurnTimeout = errors.New("openai websocket passthrough active turn read timeout")

type openAIWSPassthroughDeadlinePhase uint8

const (
	openAIWSPassthroughDeadlinePhaseFirstSemantic openAIWSPassthroughDeadlinePhase = iota + 1
	openAIWSPassthroughDeadlinePhaseActiveRead
)

type openAIWSPassthroughFirstOutputDeadline struct {
	timeout         time.Duration
	startedAt       time.Time
	requestModel    string
	reasoningEffort string
	phase           openAIWSPassthroughDeadlinePhase
}

type openAIWSPassthroughFirstOutputTimeoutError struct {
	deadline openAIWSPassthroughFirstOutputDeadline
}

func (e *openAIWSPassthroughFirstOutputTimeoutError) Error() string {
	return errOpenAIWSPassthroughFirstOutputTimeout.Error()
}

func (e *openAIWSPassthroughFirstOutputTimeoutError) Unwrap() error {
	return errOpenAIWSPassthroughFirstOutputTimeout
}

type openAIWSPassthroughActiveTurnTimeoutError struct{}

func (e *openAIWSPassthroughActiveTurnTimeoutError) Error() string {
	return errOpenAIWSPassthroughActiveTurnTimeout.Error()
}

func (e *openAIWSPassthroughActiveTurnTimeoutError) Unwrap() error {
	return errOpenAIWSPassthroughActiveTurnTimeout
}

type openAIWSPassthroughFirstOutputDeadlineState struct {
	armed      bool
	generation uint64
	deadline   openAIWSPassthroughFirstOutputDeadline
}

type openAIWSPassthroughTurnLifecycle struct {
	*streamengine.WSTurnLifecycle
}

func newOpenAIWSPassthroughTurnLifecycle(inFlight bool) *openAIWSPassthroughTurnLifecycle {
	return &openAIWSPassthroughTurnLifecycle{WSTurnLifecycle: streamengine.NewWSTurnLifecycle(inFlight)}
}

func (l *openAIWSPassthroughTurnLifecycle) beginResponseCreate(onAccepted func()) bool {
	if l == nil {
		return false
	}
	return l.BeginTurn(onAccepted)
}

func (l *openAIWSPassthroughTurnLifecycle) cancelResponseCreate() {
	if l != nil {
		l.CancelTurn()
	}
}

func (l *openAIWSPassthroughTurnLifecycle) hasInFlightTurn() bool {
	return l != nil && l.HasInFlightTurn()
}

func (l *openAIWSPassthroughTurnLifecycle) beginTerminalWrite() {
	if l != nil {
		l.BeginTerminalWrite()
	}
}

func (l *openAIWSPassthroughTurnLifecycle) finishTerminalWrite(succeeded bool, onSucceeded func()) {
	if l != nil {
		l.FinishTerminalWrite(succeeded, onSucceeded)
	}
}

type openAIWSPassthroughFirstOutputFrameConn struct {
	inner                   openaiwsv2.FrameConn
	resolveDeadline         func(payload []byte) openAIWSPassthroughFirstOutputDeadline
	activeReadTimeout       time.Duration
	onResponseCreateWritten func()
	onUpstreamFrame         func(msgType coderws.MessageType, payload []byte)

	mu              sync.Mutex
	state           openAIWSPassthroughFirstOutputDeadlineState
	deadlineChanged chan struct{}
}

func (c *openAIWSPassthroughFirstOutputFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.inner == nil {
		return coderws.MessageText, nil, errOpenAIWSConnClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	type readResult struct {
		msgType coderws.MessageType
		payload []byte
		err     error
	}
	readCtx, cancelRead := context.WithCancel(ctx)
	readResultCh := make(chan readResult, 1)
	go func() {
		msgType, payload, err := c.inner.ReadFrame(readCtx)
		readResultCh <- readResult{msgType: msgType, payload: payload, err: err}
	}()

	var timer *time.Timer
	var timerCh <-chan time.Time
	resetTimer := func() {
		state := c.deadlineState()
		if timer != nil {
			streamengine.StopAndDrainTimer(timer)
		}
		if !state.armed || state.deadline.timeout <= 0 {
			timerCh = nil
			return
		}
		remaining := time.Until(state.deadline.startedAt.Add(state.deadline.timeout))
		if remaining < 0 {
			remaining = 0
		}
		if timer == nil {
			timer = time.NewTimer(remaining)
		} else {
			timer.Reset(remaining)
		}
		timerCh = timer.C
	}
	resetTimer()

	defer func() {
		cancelRead()
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case result := <-readResultCh:
			if result.err == nil {
				c.observeUpstreamActivity(result.msgType, result.payload)
			}
			return result.msgType, result.payload, result.err
		case <-c.deadlineChanged:
			resetTimer()
		case <-timerCh:
			state := c.deadlineState()
			if !state.armed || state.deadline.timeout <= 0 || time.Now().Before(state.deadline.startedAt.Add(state.deadline.timeout)) {
				resetTimer()
				continue
			}
			if ctx.Err() != nil {
				cancelRead()
				<-readResultCh
				return coderws.MessageText, nil, ctx.Err()
			}
			cancelRead()
			<-readResultCh
			if state.deadline.phase == openAIWSPassthroughDeadlinePhaseActiveRead {
				return coderws.MessageText, nil, &openAIWSPassthroughActiveTurnTimeoutError{}
			}
			return coderws.MessageText, nil, &openAIWSPassthroughFirstOutputTimeoutError{deadline: state.deadline}
		case <-ctx.Done():
			cancelRead()
			<-readResultCh
			return coderws.MessageText, nil, ctx.Err()
		}
	}
}

func (c *openAIWSPassthroughFirstOutputFrameConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.inner == nil {
		return errOpenAIWSConnClosed
	}
	generation := uint64(0)
	isResponseCreate := msgType == coderws.MessageText && strings.TrimSpace(gjson.GetBytes(payload, "type").String()) == "response.create"
	if isResponseCreate {
		generation = c.armDeadline(payload)
	}
	if err := c.inner.WriteFrame(ctx, msgType, payload); err != nil {
		c.disarmDeadline(generation)
		return err
	}
	if isResponseCreate && c.onResponseCreateWritten != nil {
		c.onResponseCreateWritten()
	}
	return nil
}

func (c *openAIWSPassthroughFirstOutputFrameConn) Close() error {
	if c == nil || c.inner == nil {
		return nil
	}
	return c.inner.Close()
}

func (c *openAIWSPassthroughFirstOutputFrameConn) armDeadline(payload []byte) uint64 {
	if c == nil || c.resolveDeadline == nil {
		return 0
	}
	deadline := c.resolveDeadline(payload)
	if deadline.timeout <= 0 {
		return 0
	}
	if deadline.startedAt.IsZero() {
		deadline.startedAt = time.Now()
	}
	deadline.phase = openAIWSPassthroughDeadlinePhaseFirstSemantic
	c.mu.Lock()
	c.state.generation++
	generation := c.state.generation
	c.state.armed = true
	c.state.deadline = deadline
	c.mu.Unlock()
	c.notifyDeadlineChanged()
	return generation
}

func (c *openAIWSPassthroughFirstOutputFrameConn) observeUpstreamActivity(msgType coderws.MessageType, payload []byte) {
	if c == nil {
		return
	}
	if c.onUpstreamFrame != nil {
		c.onUpstreamFrame(msgType, payload)
	}
	var eventType string
	if msgType == coderws.MessageText {
		eventType = extractOpenAIWSPassthroughEventType(payload)
		if isOpenAIWSPassthroughTerminalEventType(eventType) {
			c.disarmDeadline(0)
			return
		}
	}
	state := c.deadlineState()
	if state.armed && state.deadline.phase == openAIWSPassthroughDeadlinePhaseActiveRead {
		c.armActiveReadDeadline()
		return
	}
	if msgType == coderws.MessageText && isOpenAIWSPassthroughSemanticStartEventType(eventType) {
		c.armActiveReadDeadline()
	}
}

func (c *openAIWSPassthroughFirstOutputFrameConn) armActiveReadDeadline() {
	if c == nil {
		return
	}
	if c.activeReadTimeout <= 0 {
		c.disarmDeadline(0)
		return
	}
	c.mu.Lock()
	c.state.generation++
	c.state.armed = true
	c.state.deadline = openAIWSPassthroughFirstOutputDeadline{
		timeout:   c.activeReadTimeout,
		startedAt: time.Now(),
		phase:     openAIWSPassthroughDeadlinePhaseActiveRead,
	}
	c.mu.Unlock()
	c.notifyDeadlineChanged()
}

func (c *openAIWSPassthroughFirstOutputFrameConn) disarmDeadline(generation uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.state.armed || (generation != 0 && generation != c.state.generation) {
		c.mu.Unlock()
		return
	}
	c.state.armed = false
	c.mu.Unlock()
	c.notifyDeadlineChanged()
}

func (c *openAIWSPassthroughFirstOutputFrameConn) deadlineState() openAIWSPassthroughFirstOutputDeadlineState {
	if c == nil {
		return openAIWSPassthroughFirstOutputDeadlineState{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func (c *openAIWSPassthroughFirstOutputFrameConn) notifyDeadlineChanged() {
	if c == nil || c.deadlineChanged == nil {
		return
	}
	select {
	case c.deadlineChanged <- struct{}{}:
	default:
	}
}

func extractOpenAIWSPassthroughEventType(payload []byte) string {
	var raw string
	var found bool
	if jsonForEachMember(jsonView(payload), func(key, val string) bool {
		if key == "type" {
			raw = val
			found = true
			return false
		}
		return true
	}) {
		if !found || len(raw) < 2 || raw[0] != '"' {
			return ""
		}
		return strings.TrimSpace(extractJSONMemberString(raw, false))
	}
	return strings.TrimSpace(gjson.GetBytes(payload, "type").String())
}

func isOpenAIWSPassthroughSemanticStartEventType(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	case "", "response.created", "response.in_progress", "response.output_item.added", "response.output_item.done":
		return false
	}
	return strings.Contains(eventType, ".delta") ||
		strings.HasPrefix(eventType, "response.output_text") ||
		strings.HasPrefix(eventType, "response.output")
}

func isOpenAIWSPassthroughTerminalEventType(eventType string) bool {
	switch eventType {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		return true
	default:
		return false
	}
}

func openAIWSPassthroughIsTerminalOutput(payload []byte) bool {
	return isOpenAIWSPassthroughTerminalEventType(extractOpenAIWSPassthroughEventType(payload))
}

var _ openaiwsv2.FrameConn = (*openAIWSClientFrameConn)(nil)
var _ openaiwsv2.FrameConn = (*openAIWSPassthroughFirstOutputFrameConn)(nil)

func (c *openAIWSClientFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.conn == nil {
		return coderws.MessageText, nil, errOpenAIWSConnClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	controlCtx := ctx
	if c.controlCtx != nil {
		controlCtx = c.controlCtx
	}
	// The relay owns the per-turn context, while controlCtx represents the
	// ingress lifetime. Both must be able to stop the single client reader.
	// Without this join, relay cancellation could leave conn.Read blocked until
	// the outer request ended, allowing a failover path to overlap readers.
	readCtx, cancel := context.WithCancel(controlCtx)
	stopRelayCancel := context.AfterFunc(ctx, cancel)
	defer func() {
		stopRelayCancel()
		cancel()
	}()
	msgType, payload, err := readOpenAIWSClientMessageWithTimeoutStart(
		readCtx,
		c.conn,
		c.interTurnIdleTimeout,
		coderws.StatusNormalClosure,
		"websocket idle timeout",
		c.interTurnStarted,
		func() bool { return c.waitingForNextTurn.Load() },
	)
	return msgType, payload, err
}

func (c *openAIWSClientFrameConn) markTurnStarted() {
	if c != nil {
		c.waitingForNextTurn.Store(false)
	}
}

func (c *openAIWSClientFrameConn) markTurnCompleted() {
	if c == nil {
		return
	}
	c.waitingForNextTurn.Store(true)
	select {
	case c.interTurnStarted <- struct{}{}:
	default:
	}
}

func (c *openAIWSClientFrameConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.conn == nil {
		return errOpenAIWSConnClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if msgType == coderws.MessageText {
		if normalized, changed := normalizeCompletedImageGenerationStatus(payload); changed {
			payload = normalized
		}
		if c.restoreResponseModel != nil {
			payload = c.restoreResponseModel(payload)
		}
		if c.restoreToolNames != nil {
			payload = c.restoreToolNames(payload)
		}
		eventType := extractOpenAIWSPassthroughEventType(payload)
		if sanitized, changed := sanitizeOpenAICompactionSSEDataForClient(payload, eventType); changed {
			payload = sanitized
		}
		if eventType == "error" || eventType == "response.failed" || openAIWSMessageIsFailedTerminal(eventType, payload) {
			if IsUpstreamFinancialError(0, payload) {
				redactType := eventType
				if redactType != "error" {
					redactType = "response.failed"
				}
				payload = redactUpstreamFinancialEvent(payload, redactType)
			} else if rewritten, changed := sanitizeOpenAICapacityShedErrorCodeForClient(payload); changed {
				payload = rewritten
			}
			if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(payload); changed {
				payload = stripped
			}
		}
	}
	if msgType == coderws.MessageBinary {
		eventType := extractOpenAIWSPassthroughEventType(payload)
		if sanitized, changed := sanitizeOpenAICompactionSSEDataForClient(payload, eventType); changed {
			payload = sanitized
		}
		if eventType == "error" || eventType == "response.failed" || openAIWSMessageIsFailedTerminal(eventType, payload) {
			if IsUpstreamFinancialError(0, payload) {
				redactType := eventType
				if redactType != "error" {
					redactType = "response.failed"
				}
				payload = redactUpstreamFinancialEvent(payload, redactType)
			} else if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(payload); changed {
				payload = stripped
			}
		}
	}
	return WriteCapturedWSClient(ctx, c.conn, msgType, payload)
}

func (c *openAIWSClientFrameConn) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	streamengine.CloseWSNormal(c.conn)
	return nil
}

func (s *OpenAIGatewayService) proxyResponsesWebSocketV2Passthrough(
	ctx context.Context,
	c *gin.Context,
	clientConn GatewayClientWebSocket,
	account *Account,
	token string,
	firstClientMessage []byte,
	hooks *OpenAIWSIngressHooks,
	wsDecision OpenAIWSProtocolDecision,
) error {
	// The same request context survives scheduler failover attempts. Clear any
	// reverse mapping installed by the prior account before processing frames.
	setCodexToolNameReverse(c, nil)
	if s == nil {
		return errors.New("service is nil")
	}
	if clientConn == nil {
		return errors.New("client websocket is nil")
	}
	if account == nil {
		return errors.New("account is nil")
	}
	if err := validateOpenAIWSBearerToken(account, token); err != nil {
		return err
	}
	if isOpenAIResponsesLiteWebSocketPayload(nil, firstClientMessage) {
		liteFirstMessage, _, liteErr := normalizeOpenAIResponsesLitePayloadForAccount(firstClientMessage, account)
		if liteErr != nil {
			return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, liteErr.Error(), liteErr)
		}
		firstClientMessage = liteFirstMessage
	}
	originalFirstClientMessage := firstClientMessage
	requestModel := strings.TrimSpace(gjson.GetBytes(firstClientMessage, "model").String())
	requestPreviousResponseID := strings.TrimSpace(gjson.GetBytes(firstClientMessage, "previous_response_id").String())
	promptCacheKey := strings.TrimSpace(gjson.GetBytes(firstClientMessage, "prompt_cache_key").String())
	logOpenAIWSV2Passthrough(
		"relay_start account_id=%d model=%s previous_response_id=%s first_message_type=%s first_message_bytes=%d",
		account.ID,
		truncateOpenAIWSLogValue(requestModel, openAIWSLogValueMaxLen),
		truncateOpenAIWSLogValue(requestPreviousResponseID, openAIWSIDValueMaxLen),
		openaiwsv2RelayMessageTypeName(coderws.MessageText),
		len(firstClientMessage),
	)

	// Apply OpenAI Fast Policy on the first response.create frame. Subsequent
	// frames are filtered via a wrapping FrameConn below so every client→
	// upstream frame goes through the same policy evaluator/normalize/scope as
	// HTTP entrypoints.
	//
	// We capture the session-level model from the first frame here so the
	// per-frame filter (below) can fall back to it when a follow-up frame
	// omits "model" — Realtime clients are allowed to send response.create
	// without re-stating the model, in which case the upstream uses the model
	// negotiated at session.update time. Without this fallback, an empty
	// model would miss any admin-configured model whitelist and be silently
	// passed through, defeating that policy on every frame after the first.
	if field, conflict := openAIWSConflictingPassthroughFrameField(firstClientMessage); conflict {
		return openAIWSDuplicateFrameCloseError(field)
	}
	initialTurn := 1
	if hooks != nil && hooks.InitialTurnNumber > 1 {
		initialTurn = hooks.InitialTurnNumber
	}
	initialRequestModel := ""
	if initialTurn > 1 {
		// Failover replay of a subsequent turn may have switched models relative
		// to Turn 1; extract this frame's explicit model first and run per-turn
		// admission hooks BEFORE MapRequestModel, fast policy, and upstream dial.
		initialRequestModel = openAIWSPassthroughRequestModelForFrame(firstClientMessage)
		if initialRequestModel == "" && hooks != nil {
			initialRequestModel = strings.TrimSpace(hooks.InitialRequestModel)
		}
		if hooks != nil {
			if hooks.PrepareTurnPayload != nil {
				hooks.PrepareTurnPayload(initialTurn, firstClientMessage, initialRequestModel)
			}
			if hooks.BeforeTurn != nil {
				if err := hooks.BeforeTurn(initialTurn); err != nil {
					return err
				}
			}
			if hooks.BeforeRequest != nil {
				if next, err := hooks.BeforeRequest(initialTurn, firstClientMessage, initialRequestModel); err != nil {
					return err
				} else if next != nil {
					firstClientMessage = next
				}
			}
		}
	} else {
		if hooks != nil {
			initialRequestModel = strings.TrimSpace(hooks.InitialRequestModel)
		}
		if initialRequestModel == "" {
			initialRequestModel = openAIWSPassthroughRequestModelForFrame(firstClientMessage)
		}
	}
	if hooks != nil && hooks.MapRequestModel != nil {
		mappedModel, mapErr := hooks.MapRequestModel(initialTurn, initialRequestModel)
		if mapErr != nil {
			return mapErr
		}
		if mappedModel = strings.TrimSpace(mappedModel); mappedModel != "" {
			firstClientMessage = s.ReplaceModelInBody(firstClientMessage, mappedModel)
		}
	}
	capturedSessionModel := openAIWSPassthroughPolicyModelForFrame(account, firstClientMessage)
	if capturedSessionModel != "" && capturedSessionModel != strings.TrimSpace(gjson.GetBytes(firstClientMessage, "model").String()) {
		firstClientMessage = s.ReplaceModelInBody(firstClientMessage, capturedSessionModel)
	}
	// Apply the reasoning effort policy after MapRequestModel resolves the
	// effective upstream model so aliases cannot bypass GPT-6.3 persistent rules.
	if next, policyErr := applyOpenAIWSReasoningEffortPolicyForModels(firstClientMessage, hooks, initialRequestModel, strings.TrimSpace(gjson.GetBytes(firstClientMessage, "model").String())); policyErr != nil {
		return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, policyErr.Error(), policyErr)
	} else {
		firstClientMessage = next
	}
	firstMessageResponsesLite := isOpenAIResponsesLiteWebSocketPayload(nil, firstClientMessage)
	if normalized, compatibilityChanged, normalizeErr := normalizeOpenAIResponsesWebSocketCompatibilityBody(firstClientMessage, account, firstMessageResponsesLite); normalizeErr != nil {
		return fmt.Errorf("normalize first websocket response.create: %w", normalizeErr)
	} else if compatibilityChanged {
		firstClientMessage = normalized
	}
	var activeNativeReasoning atomic.Pointer[deepSeekNativeReasoningRecorder]
	if strings.TrimSpace(gjson.GetBytes(firstClientMessage, "type").String()) == "response.create" {
		firstClientMessage = s.prepareDeepSeekNativeReasoningReplay(c, account, firstClientMessage)
		activeNativeReasoning.Store(s.newDeepSeekNativeReasoningRecorder(c, account))
	}
	if account.IsOpenAIOAuthLike() {
		aliasedBody, reverse, aliased, aliasErr := aliasOpenAIOAuthReservedToolNamesBody(firstClientMessage)
		if aliasErr != nil {
			return aliasErr
		}
		updateCodexToolNameReverseForWSFrame(c, firstClientMessage, reverse)
		if aliased {
			firstClientMessage = aliasedBody
		}
	}
	var wsClientHeaders http.Header
	if c != nil && c.Request != nil {
		wsClientHeaders = c.Request.Header
	}
	outboundOriginator := s.resolveCodexOutboundOriginatorForRequest(account, wsClientHeaders)
	accountScopedFirst, accountScoped, scopeErr := applyCodexAccountIdentityClientMetadataRaw(firstClientMessage, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c), outboundOriginator)
	if scopeErr != nil {
		return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket identity metadata", scopeErr)
	}
	if accountScoped {
		firstClientMessage = accountScopedFirst
	}
	// Client→upstream filtering and relay callbacks run in separate goroutines.
	// Keep the session model synchronized when a client sends session.update,
	// so failure accounting and synthesized terminal events never race with the
	// policy filter.
	var capturedSessionModelState atomic.Value
	capturedSessionModelState.Store(capturedSessionModel)
	loadCapturedSessionModel := func() string {
		model, _ := capturedSessionModelState.Load().(string)
		return strings.TrimSpace(model)
	}
	usageMeta := newOpenAIWSPassthroughUsageMeta(initialRequestModel, firstClientMessage)
	updatedFirst, blocked, policyErr := s.applyOpenAIFastPolicyToWSResponseCreate(ctx, account, capturedSessionModel, firstClientMessage)
	if policyErr != nil {
		return fmt.Errorf("apply openai fast policy on first ws frame: %w", policyErr)
	}
	if blocked != nil {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		// coder/websocket@v1.8.14 Conn.Write is synchronous: it acquires
		// writeFrameMu, writes the entire frame, and Flushes the underlying
		// bufio writer before returning (write.go:42 → write.go:307-311).
		// The subsequent close handshake re-acquires the same writeFrameMu
		// to send the close frame, so the error event is guaranteed to
		// reach the kernel send buffer before any close frame is queued.
		// No explicit flush hop is required here.
		eventBytes := buildOpenAIFastPolicyBlockedWSEvent(blocked)
		if eventBytes != nil {
			writeCtx, cancelWrite := context.WithTimeout(ctx, s.openAIWSWriteTimeout())
			_ = WriteCapturedWSClient(writeCtx, clientConn, coderws.MessageText, eventBytes)
			cancelWrite()
		}
		return NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, blocked.Message, blocked)
	}
	firstClientMessage = updatedFirst
	if extractOpenAIWSPassthroughEventType(firstClientMessage) == "response.create" {
		firstClientMessage = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, firstClientMessage, incompleteProtocolOpenAIResponses, capturedSessionModel, initialRequestModel)
	}

	// 在 policy filter 之后再提取 service_tier / reasoning_effort 用于
	// usage 上报：filter 命中时 service_tier 已经从 firstClientMessage 中删除，
	// 最终出站 tier 应为 nil，而不是用户最初请求的 "priority"。观察到的回包
	// tier 单独保存在 UpstreamResponseServiceTier，由 usage 阶段统一决策。
	// HTTP 入口（line ~2728 extractOpenAIServiceTier(reqBody)）
	// 与 WS ingress（openai_ws_forwarder.go:2991 取自 payload）的语义一致。
	//
	// 多轮 passthrough：OpenAI Realtime / Responses WS 协议允许客户端在
	// 同一连接的不同 response.create 帧上发送不同 service_tier（参考
	// codex-rs/core/src/client.rs build_responses_request 每次重新填值）。
	// 因此使用 atomic.Pointer[string] 在 filter（runClientToUpstream
	// goroutine）和 OnTurnComplete / final result（runUpstreamToClient
	// goroutine）之间同步当前 turn 的 usage metadata。
	usageMeta.initFromFirstFrame(firstClientMessage, capturedSessionModel)
	usageMeta.captureRequestedReasoningEffort(originalFirstClientMessage, capturedSessionModel, initialRequestModel)
	_, initialUpstreamModel := usageMeta.turnModels(initialRequestModel)
	SetOpsUpstreamModel(c, initialUpstreamModel)
	wsURL, err := s.buildOpenAIResponsesWSURL(account)
	if err != nil {
		return fmt.Errorf("build ws url: %w", err)
	}
	wsHost := "-"
	wsPath := "-"
	if parsedURL, parseErr := url.Parse(wsURL); parseErr == nil && parsedURL != nil {
		wsHost = normalizeOpenAIWSLogValue(parsedURL.Host)
		wsPath = normalizeOpenAIWSLogValue(parsedURL.Path)
	}
	logOpenAIWSV2Passthrough(
		"relay_dial_start account_id=%d ws_host=%s ws_path=%s proxy_enabled=%v",
		account.ID,
		wsHost,
		wsPath,
		account.ProxyID != nil && account.Proxy != nil,
	)

	isCodexCLI := false
	if c != nil {
		isCodexCLI = openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator"))
	}
	if s.cfg != nil && s.cfg.Gateway.ForceCodexCLI {
		isCodexCLI = true
	}
	turnState := ""
	turnMetadata := ""
	if c != nil {
		turnState = strings.TrimSpace(c.GetHeader(openAIWSTurnStateHeader))
		turnMetadata = strings.TrimSpace(c.GetHeader(openAIWSTurnMetadataHeader))
	}
	headers, _, buildHdrErr := s.buildOpenAIWSHeaders(
		ctx,
		c,
		account,
		token,
		wsDecision,
		isCodexCLI,
		turnState,
		turnMetadata,
		promptCacheKey,
		gjson.GetBytes(firstClientMessage, "model").String(),
		gjson.GetBytes(firstClientMessage, "service_tier").String(),
	)
	if buildHdrErr != nil {
		return fmt.Errorf("build ws headers: %w", buildHdrErr)
	}
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}

	dialer := s.getOpenAIWSPassthroughDialer()
	if dialer == nil {
		return errors.New("openai ws passthrough dialer is nil")
	}

	agentTaskRecoveryTried := false
	var upstreamConn openAIWSClientConn
	statusCode := 0
	var handshakeHeaders http.Header
	for {
		headers, err = s.refreshOpenAIAgentIdentityHeaders(ctx, account, headers)
		if err != nil {
			return fmt.Errorf("refresh ws authentication headers: %w", err)
		}
		dialCtx, cancelDial := context.WithTimeout(WithSelfOperatedAccountOutboundGuard(ctx, account), s.openAIWSDialTimeout())
		finishCapture := captureOpenAIWSHandshake(ctx, account.ID, wsURL)
		upstreamConn, statusCode, handshakeHeaders, err = dialer.Dial(dialCtx, wsURL, headers, proxyURL)
		finishCapture(statusCode, handshakeHeaders, err)
		cancelDial()
		if err == nil {
			break
		}
		var handshakeErr *openAIWSHandshakeError
		responseBody := []byte(nil)
		if errors.As(err, &handshakeErr) && handshakeErr != nil {
			responseBody = handshakeErr.Body
		}
		dialErr := &openAIWSDialError{StatusCode: statusCode, ResponseHeaders: cloneHeader(handshakeHeaders), ResponseBody: responseBody, Err: err}
		if s.isAgentIdentityAccount(ctx, account) && isAgentIdentityTaskInvalidWSDialError(dialErr) && !agentTaskRecoveryTried {
			agentTaskRecoveryTried = true
			if recoveryErr := s.recoverAgentIdentityTask(ctx, account, account.GetCredential("task_id")); recoveryErr != nil {
				return fmt.Errorf("agent identity task recovery failed: %w", recoveryErr)
			}
			continue
		}
		logOpenAIWSV2Passthrough(
			"relay_dial_failed account_id=%d status_code=%d err=%s",
			account.ID,
			statusCode,
			truncateOpenAIWSLogValue(err.Error(), openAIWSLogValueMaxLen),
		)
		s.handleOpenAIWSDialTransientFailure(ctx, account, capturedSessionModel, dialErr)
		if statusCode == http.StatusTooManyRequests {
			s.persistOpenAIWSRateLimitSignal(ctx, account, handshakeHeaders, nil, "rate_limit_exceeded", "rate_limit_error", strings.TrimSpace(err.Error()), capturedSessionModel)
			return s.newOpenAIWSRateLimitFailoverError(account, handshakeHeaders, nil, err.Error())
		}
		return s.mapOpenAIWSPassthroughDialError(ctx, err, statusCode, handshakeHeaders)
	}
	defer func() {
		_ = upstreamConn.Close()
	}()
	logOpenAIWSV2Passthrough(
		"relay_dial_ok account_id=%d status_code=%d upstream_request_id=%s",
		account.ID,
		statusCode,
		openAIWSHeaderValueForLog(handshakeHeaders, "x-request-id"),
	)

	upstreamFrameConn, ok := upstreamConn.(openaiwsv2.FrameConn)
	if !ok {
		return errors.New("openai ws passthrough upstream connection does not support frame relay")
	}
	if capture := requestcapture.FromContext(ctx); capture != nil {
		capture.BindAccount(account.ID)
		upstreamFrameConn = &captureUpstreamFrameConn{FrameConn: upstreamFrameConn, capture: capture, account: account.ID, route: openAIWSCaptureRoute(ctx, wsURL)}
	}
	var activeTurnCapture atomic.Pointer[zerooutputdiag.Capture]
	turnOffset := initialTurn - 1
	resolveTurnCapture := func(turnNo int) *zerooutputdiag.Capture {
		if hooks != nil && hooks.TurnZeroOutputCapture != nil {
			return hooks.TurnZeroOutputCapture(turnNo)
		}
		if turnNo == turnOffset+1 {
			return zerooutputdiag.CaptureFrom(ctx)
		}
		return nil
	}
	relayUpstreamFrameConn := &openAIWSPassthroughFirstOutputFrameConn{
		inner:             upstreamFrameConn,
		activeReadTimeout: s.openAIWSPassthroughIdleTimeout(),
		deadlineChanged:   make(chan struct{}, 1),
		onResponseCreateWritten: func() {
			if cap := activeTurnCapture.Load(); cap != nil {
				cap.MarkNonHTTPRequestWritten()
			}
		},
		onUpstreamFrame: func(msgType coderws.MessageType, payload []byte) {
			if msgType != coderws.MessageText {
				return
			}
			eventType := extractOpenAIWSPassthroughEventType(payload)
			if rec := activeNativeReasoning.Load(); rec != nil {
				rec.ObserveFrame(parseOpenAISSEDataFrame(payload, eventType))
			}
			if cap := activeTurnCapture.Load(); cap != nil {
				cap.ObserveNonHTTPPayload(eventType, payload)
			}
			if isOpenAICompactionInspectableEventType(eventType) {
				reqM, upM := usageMeta.turnModels("")
				s.observeOpenAICompactionSSEFrame(ctx, account, reqM, upM, eventType, payload)
			}
		},
		resolveDeadline: func(payload []byte) openAIWSPassthroughFirstOutputDeadline {
			reasoningEffort := ""
			if current := usageMeta.reasoningEffort.Load(); current != nil {
				reasoningEffort = *current
			}
			timeout := s.openAIFirstOutputTimeout(reasoningEffort)
			if timeout <= 0 {
				timeout = s.openAIWSPassthroughIdleTimeout()
			}
			model := openAIWSPassthroughRequestModelForFrame(payload)
			if model == "" {
				model = usageMeta.requestModelForFrame(payload)
			}
			if model == "" {
				model = requestModel
			}
			return openAIWSPassthroughFirstOutputDeadline{
				timeout:         timeout,
				startedAt:       time.Now(),
				requestModel:    model,
				reasoningEffort: reasoningEffort,
			}
		},
	}

	// The group is fixed for this connection. Capture its presentation policy
	// before relay goroutines start; BeforeTurn may replace c.Request later.
	returnRequestedModel := ContextShouldReturnRequestedModel(c)
	completedTurns := atomic.Int32{}
	var activeResponseID atomic.Value
	turnLifecycle := newOpenAIWSPassthroughTurnLifecycle(true)
	var acceptedTurnStartedAt atomic.Pointer[time.Time]
	// The response.create of the turn in flight, as sent upstream. A turn cut off by
	// the client leaving has no usage; its input is estimated from this body.
	var turnRequestBody atomic.Pointer[[]byte]
	clientFrameConn := &openAIWSClientFrameConn{
		conn:                 clientConn,
		controlCtx:           ctx,
		interTurnIdleTimeout: s.openAIWSIngressInterTurnIdleTimeout(),
		interTurnStarted:     make(chan struct{}, 1),
		restoreResponseModel: func(payload []byte) []byte {
			requestModel, upstreamModel := usageMeta.turnModels("")
			if returnRequestedModel {
				return RewriteRequestedModelResponse(payload, "realtime", usageMeta.clientResponseModel(payload))
			}
			eventType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
			if !openAIWSEventMayContainModel(eventType) {
				return payload
			}
			return replaceOpenAIWSMessageModel(payload, upstreamModel, requestModel)
		},
		restoreToolNames: func(payload []byte) []byte {
			return restoreCodexToolNamesFromContext(c, payload)
		},
	}
	policyClientConn := &openAIWSPolicyEnforcingFrameConn{
		inner: clientFrameConn,
		// The filter and relay callbacks run in different goroutines; the
		// session-level model is synchronized through capturedSessionModelState.
		filter: func(msgType coderws.MessageType, payload []byte) (out []byte, blocked *OpenAIFastBlockedError, filterErr error) {
			if msgType != coderws.MessageText && msgType != coderws.MessageBinary {
				return payload, nil, nil
			}
			// Reject malformed JSON or duplicate control/model/tool/billing keys BEFORE
			// reading "type" via gjson (first-key-wins), preventing duplicate-"type" /
			// duplicate-"session" / duplicate-"model" / duplicate-"tools" smuggling from
			// bypassing per-turn auth, billing, allowlist, fast-policy, or image gates.
			if !validJSON(payload) {
				return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket request payload", errors.New("invalid json"))
			}
			if field, conflict := openAIWSConflictingPassthroughFrameField(payload); conflict {
				return payload, nil, openAIWSDuplicateFrameCloseError(field)
			}
			eventType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
			isResponseCreate := eventType == "response.create"
			responseCreateAt := time.Time{}
			acceptedTurn := false
			if isResponseCreate {
				responseCreateAt = time.Now()
				if !turnLifecycle.beginResponseCreate(clientFrameConn.markTurnStarted) {
					err := errors.New("overlapping response.create is not supported")
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, err.Error(), err)
				}
				defer func() {
					if !acceptedTurn {
						turnLifecycle.cancelResponseCreate()
					}
				}()
			}
			responsesLite := isResponseCreate && isOpenAIResponsesLiteWebSocketPayload(nil, payload)
			if isResponseCreate {
				if normalized, compatibilityChanged, normalizeErr := normalizeOpenAIResponsesWebSocketCompatibilityBody(payload, account, responsesLite); normalizeErr != nil {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket request payload", normalizeErr)
				} else if compatibilityChanged {
					payload = normalized
				}
			}
			if account.IsOpenAIOAuthLike() && (isResponseCreate || eventType == "session.update") {
				aliasedBody, reverse, aliased, aliasErr := aliasOpenAIOAuthReservedToolNamesBody(payload)
				if aliasErr != nil {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, aliasErr.Error(), aliasErr)
				}
				updateCodexToolNameReverseForWSFrame(c, payload, reverse)
				if aliased {
					payload = aliasedBody
				}
			}
			if isResponseCreate || eventType == "session.update" {
				accountScopedPayload, accountScoped, scopeErr := applyCodexAccountIdentityClientMetadataRaw(payload, codexAccountIdentitySource(c, account), getAPIKeyIDFromContext(c), outboundOriginator)
				if scopeErr != nil {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, "invalid websocket identity metadata", scopeErr)
				}
				if accountScoped {
					payload = accountScopedPayload
				}
			}
			var originalResponseCreate []byte
			if isResponseCreate {
				if responsesLite {
					litePayload, _, liteErr := normalizeOpenAIResponsesLitePayloadForAccount(payload, account)
					if liteErr != nil {
						return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, liteErr.Error(), liteErr)
					}
					payload = litePayload
				}
				originalResponseCreate = payload
			}
			turnNo := turnOffset + int(completedTurns.Load()) + 1
			requestModelForThisFrame := ""
			if isResponseCreate {
				requestModelForThisFrame = usageMeta.requestModelForFrame(payload)
				if len(requestModelForThisFrame) > MaxGatewayModelNameLength {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, ErrModelNameTooLong.Error(), ErrModelNameTooLong)
				}
				if requestModelForThisFrame == "" {
					requestModelForThisFrame = loadCapturedSessionModel()
				}
				// Passthrough has no relay-level BeforeTurn callback. Record the
				// current turn payload/model first so BeforeTurn's inflight
				// reservation uses the real turn payload, then run admission
				// immediately before BeforeRequest and upstream forwarding.
				if hooks != nil && hooks.PrepareTurnPayload != nil {
					hooks.PrepareTurnPayload(turnNo, payload, requestModelForThisFrame)
				}
				if hooks != nil && hooks.BeforeTurn != nil {
					if err := hooks.BeforeTurn(turnNo); err != nil {
						return payload, nil, err
					}
				}
				if hooks != nil && hooks.BeforeRequest != nil {
					if next, err := hooks.BeforeRequest(turnNo, payload, requestModelForThisFrame); err != nil {
						return payload, nil, err
					} else if next != nil {
						payload = next
					}
				}
				if hooks != nil && hooks.MapRequestModel != nil {
					upstreamModel, err := hooks.MapRequestModel(turnNo, requestModelForThisFrame)
					if err != nil {
						return payload, nil, err
					}
					if upstreamModel = strings.TrimSpace(upstreamModel); upstreamModel != "" {
						payload = s.ReplaceModelInBody(payload, upstreamModel)
					}
				}
			}
			// 在评估策略前先刷新 captured session model：客户端可能通过
			// session.update 修改 session-level model（Realtime /
			// Responses WS 协议允许），如果不刷新就会出现
			// "首帧 model=gpt-4o（pass）→ session.update 改成 gpt-5.5
			// → 不带 model 的 response.create fallback 到 gpt-4o" 的
			// 绕过路径。这里只看 session.update 事件中的 session.model
			// 字段，response.create 自己的 model 仍然由其本帧字段决定。
			if updated := openAIWSPassthroughPolicyModelFromSessionFrame(account, payload); updated != "" {
				if len(updated) > MaxGatewayModelNameLength {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, ErrModelNameTooLong.Error(), ErrModelNameTooLong)
				}
				if apiKey := getAPIKeyFromContext(c); apiKey != nil && apiKey.Group != nil && apiKey.Group.HasModelRestrictions() && !apiKey.Group.AllowsModel(updated) {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, fmt.Sprintf("Model %q is not available for this group", updated), nil)
				}
				capturedSessionModelState.Store(updated)
			}
			if eventType == "session.update" {
				if apiKey := getAPIKeyFromContext(c); apiKey != nil && !GroupAllowsImageGenerationLatest(ctx, apiKey.Group) {
					if sessionObj := gjson.GetBytes(payload, "session"); sessionObj.IsObject() &&
						IsExplicitImageGenerationIntent(nil, "/v1/responses", strings.TrimSpace(sessionObj.Get("model").String()), []byte(sessionObj.Raw)) {
						return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, ImageGenerationPermissionMessage(), nil)
					}
				}
			}
			usageMeta.updateSessionRequestModel(payload)
			if requestModelForThisFrame == "" {
				requestModelForThisFrame = usageMeta.requestModelForFrame(payload)
			}
			// Per-frame model first; if the client omits "model" on a
			// follow-up frame (legal in Realtime), fall back to the
			// session-level model captured from the first frame so the
			// model whitelist still resolves. An empty model would miss
			// any whitelist and silently fall back to pass.
			model := openAIWSPassthroughPolicyModelForFrame(account, payload)
			if model == "" {
				model = loadCapturedSessionModel()
			}
			if isResponseCreate && model != "" && model != strings.TrimSpace(gjson.GetBytes(payload, "model").String()) {
				payload = s.ReplaceModelInBody(payload, model)
			}
			if isResponseCreate {
				// Resolve the turn model before enforcing reasoning policy so
				// follow-up frames omitting model cannot bypass GPT-6.3
				// persistent-mode caps or deny rules.
				if next, policyErr := applyOpenAIWSReasoningEffortPolicyForModels(payload, hooks, requestModelForThisFrame, model); policyErr != nil {
					return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, policyErr.Error(), policyErr)
				} else {
					payload = next
				}
			}
			var nextNativeReasoning *deepSeekNativeReasoningRecorder
			if isResponseCreate {
				if apiKey := getAPIKeyFromContext(c); apiKey != nil && !GroupAllowsImageGenerationLatest(ctx, apiKey.Group) {
					if IsExplicitImageGenerationIntent(nil, "/v1/responses", model, payload) ||
						IsExplicitImageGenerationIntent(nil, "/v1/responses", requestModelForThisFrame, payload) {
						return payload, nil, NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, ImageGenerationPermissionMessage(), nil)
					}
				}
				payload = s.prepareDeepSeekNativeReasoningReplay(c, account, payload)
				nextNativeReasoning = s.newDeepSeekNativeReasoningRecorder(c, account)
			}
			out, blocked, policyErr := s.applyOpenAIFastPolicyToWSResponseCreate(ctx, account, model, payload)
			// 多轮 passthrough usage：仅在成功（non-block / non-err）
			// 的 response.create 帧上更新 usageMeta，使用
			// filter 处理后的 payload，与首帧 policy-after-extract 语义
			// 保持一致（参见上方 extractOpenAIServiceTierFromBody 注释）。
			//   - 非 response.create 帧（response.cancel /
			//     conversation.item.create / session.update 等）不携带
			//     per-response metadata，不应覆盖前一轮值。
			//   - blocked != nil：该帧不会发送上游，usage metadata 应保持
			//     上一轮值。
			//   - policyErr != nil：异常路径，保持上一轮值。
			//   - 不带 service_tier 的 response.create 会让
			//     extractOpenAIServiceTierFromBody 返回 nil；这里有意
			//     覆盖（Store(nil)），因为 OpenAI 上游对该帧实际不传
			//     service_tier 时按 default 处理，billing 应如实反映。
			if policyErr == nil && blocked == nil && isResponseCreate {
				out = applyOutboundMaxOutputTokensCap(ctx, c, s.settingService, s.billingService, account, out, incompleteProtocolOpenAIResponses, model, requestModelForThisFrame)
				usageMeta.captureRequestedReasoningEffort(originalResponseCreate, model, requestModelForThisFrame)
				usageMeta.updateFromResponseCreate(out, model, requestModelForThisFrame)
				_, actualModel := usageMeta.turnModels(requestModelForThisFrame)
				SetOpsUpstreamModel(c, actualModel)
				responseCreateAtCopy := responseCreateAt
				acceptedTurnStartedAt.Store(&responseCreateAtCopy)
				acceptedBody := out
				turnRequestBody.Store(&acceptedBody)
				if nextCap := resolveTurnCapture(turnNo); nextCap != nil {
					nextCap.ResetNonHTTPAttempt(account.ID)
					activeTurnCapture.Store(nextCap)
				}
				activeNativeReasoning.Store(nextNativeReasoning)
				acceptedTurn = true
			}
			return out, blocked, policyErr
		},
		onBlock: func(blocked *OpenAIFastBlockedError) {
			MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
			// See note above on Conn.Write being synchronous w.r.t. flush;
			// no explicit flush is required to ensure the error event lands
			// before the close frame.
			eventBytes := buildOpenAIFastPolicyBlockedWSEvent(blocked)
			if eventBytes == nil {
				return
			}
			writeCtx, cancel := context.WithTimeout(ctx, s.openAIWSWriteTimeout())
			_ = WriteCapturedWSClient(writeCtx, clientConn, coderws.MessageText, eventBytes)
			cancel()
		},
	}
	if turn1Cap := resolveTurnCapture(turnOffset + 1); turn1Cap != nil {
		turn1Cap.ResetNonHTTPAttempt(account.ID)
		activeTurnCapture.Store(turn1Cap)
	}
	upstreamFirstMessageSent := false
	firstWriteCtx, cancelFirstWrite := context.WithTimeout(ctx, s.openAIWSWriteTimeout())
	firstWriteErr := relayUpstreamFrameConn.WriteFrame(firstWriteCtx, coderws.MessageText, firstClientMessage)
	cancelFirstWrite()
	if firstWriteErr != nil {
		return wrapOpenAIWSIngressTurnError(
			"write_upstream",
			fmt.Errorf("write first upstream websocket request: %w", firstWriteErr),
			false,
		)
	}
	if cap := activeTurnCapture.Load(); cap != nil {
		cap.MarkNonHTTPRequestWritten()
	}
	upstreamFirstMessageSent = true
	firstTurnBody := firstClientMessage
	turnRequestBody.Store(&firstTurnBody)

	readNextClientFrame := func(readCtx context.Context, conn openaiwsv2.FrameConn) (coderws.MessageType, []byte, error) {
		for {
			msgType, payload, readErr := conn.ReadFrame(readCtx)
			if readErr != nil {
				return msgType, payload, readErr
			}
			if msgType == coderws.MessageText || msgType == coderws.MessageBinary {
				eventType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
				if eventType == "response.create" {
					return msgType, payload, nil
				}
				if !isAllowedOpenAIWSPassthroughControlFrameType(eventType) {
					return msgType, payload, NewOpenAIWSClientCloseError(
						coderws.StatusPolicyViolation,
						fmt.Sprintf("unsupported websocket event type %.64q", eventType),
						nil,
					)
				}
			}
			if writeErr := upstreamFrameConn.WriteFrame(readCtx, msgType, payload); writeErr != nil {
				return msgType, payload, writeErr
			}
		}
	}

	firstTurnStartedAt := time.Time{}
	if hooks != nil {
		firstTurnStartedAt = hooks.InitialTurnStartedAt
	}
	imageTracker := newOpenAIWSPassthroughImageTracker()
	failureAccountSideEffectsApplied := false
	relayResult, relayExit := openaiwsv2.RunEntry(openaiwsv2.EntryInput{
		Ctx:                ctx,
		ClientConn:         policyClientConn,
		UpstreamConn:       relayUpstreamFrameConn,
		FirstClientMessage: firstClientMessage,
		Options: openaiwsv2.RelayOptions{
			WriteTimeout:       s.openAIWSWriteTimeout(),
			FirstTurnStartedAt: firstTurnStartedAt,
			TakeNextTurnStartedAt: func() time.Time {
				startedAt := acceptedTurnStartedAt.Swap(nil)
				if startedAt == nil {
					return time.Time{}
				}
				return *startedAt
			},
			// Passthrough idle is enforced only after a completed turn by
			// clientFrameConn. The relay-wide activity watchdog would also
			// terminate a healthy active upstream turn.
			IdleTimeout:                     0,
			FirstMessageType:                coderws.MessageText,
			FirstMessageSent:                upstreamFirstMessageSent,
			StartClientAfterFirstDownstream: true,
			ReadClientFrame:                 readNextClientFrame,
			OnUsageParseFailure: func(eventType string, usageRaw string) {
				logOpenAIWSV2Passthrough(
					"usage_parse_failed event_type=%s usage_raw=%s",
					truncateOpenAIWSLogValue(eventType, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(usageRaw, openAIWSLogValueMaxLen),
				)
			},
			OnUpstreamTextMessage: func(payload []byte) {
				imageTracker.Observe(coderws.MessageText, payload)
			},
			OnTurnComplete: func(turn openaiwsv2.RelayTurnResult) {
				turnNo := turnOffset + int(completedTurns.Add(1))
				if hooks != nil && hooks.TurnStarted != nil && !turn.StartedAt.IsZero() {
					hooks.TurnStarted(turnNo, turn.StartedAt)
				}
				turnRequestModel, turnUpstreamModel := usageMeta.turnModels(turn.RequestModel)
				turnImageCount, turnImageSizes := imageTracker.CompleteTurn()
				turnResult := &OpenAIForwardResult{
					RequestID: turn.RequestID,
					Usage: OpenAIUsage{
						InputTokens:              turn.Usage.InputTokens,
						OutputTokens:             turn.Usage.OutputTokens,
						CacheCreationInputTokens: turn.Usage.CacheCreationInputTokens,
						CacheCreation5mTokens:    turn.Usage.CacheCreation5mTokens,
						CacheCreation1hTokens:    turn.Usage.CacheCreation1hTokens,
						CacheReadInputTokens:     turn.Usage.CacheReadInputTokens,
						ImageOutputTokens:        turn.Usage.ImageOutputTokens,
					},
					Model:                         turnRequestModel,
					UpstreamModel:                 openAIWSDifferentModel(turnRequestModel, turnUpstreamModel),
					UpstreamResponseModel:         turn.ResponseModel,
					UpstreamResponseModelConflict: turn.ResponseModelConflict,
					UpstreamResponseServiceTier:   normalizeObservedOpenAIServiceTier(turn.ResponseServiceTier),
					ServiceTier:                   usageMeta.serviceTier.Load(),
					ReasoningEffort:               usageMeta.reasoningEffort.Load(),
					RequestedReasoningEffort:      usageMeta.requestedReasoningEffort.Load(),
					Stream:                        true,
					OpenAIWSMode:                  true,
					UpstreamTerminalEvent:         normalizeOpenAIWSTerminalEvent(turn.TerminalEventType),
					IncompleteStream:              turn.Abandoned || strings.TrimSpace(turn.TerminalEventType) == "",
					UpstreamHeaders:               buildWSUpstreamHeaders(handshakeHeaders, turn.RequestID),
					ResponseHeaders:               cloneHeader(handshakeHeaders),
					Duration:                      turn.Duration,
					FirstTokenMs:                  turn.FirstTokenMs,
					ImageCount:                    turnImageCount,
					ImageOutputSizes:              turnImageSizes,
				}
				if turn.Abandoned {
					// The client left while this turn was running and the upstream was
					// closed, so no terminal event reported its usage. Estimate what the
					// upstream never reported; anything it did report is kept.
					turnResult.ClientDisconnect = true
					var requestBody []byte
					if body := turnRequestBody.Load(); body != nil {
						requestBody = *body
					}
					applyIncompleteOpenAIWSTurnUsage(account, &turnResult.Usage, turn.OutputTokens, requestBody, incompleteOpenAIWSTurn{
						mode:       "passthrough",
						model:      turnUpstreamModel,
						responseID: turn.RequestID,
					})
				}
				logOpenAIWSV2Passthrough(
					"relay_turn_completed account_id=%d turn=%d request_id=%s terminal_event=%s abandoned=%v turn_requested_model=%s turn_upstream_model=%s duration_ms=%d first_token_ms=%d input_tokens=%d output_tokens=%d cache_read_tokens=%d",
					account.ID,
					turnNo,
					truncateOpenAIWSLogValue(turnResult.RequestID, openAIWSIDValueMaxLen),
					truncateOpenAIWSLogValue(turn.TerminalEventType, openAIWSLogValueMaxLen),
					turn.Abandoned,
					truncateOpenAIWSLogValue(turnRequestModel, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(turnUpstreamModel, openAIWSLogValueMaxLen),
					turnResult.Duration.Milliseconds(),
					openAIWSFirstTokenMsForLog(turnResult.FirstTokenMs),
					turnResult.Usage.InputTokens,
					turnResult.Usage.OutputTokens,
					turnResult.Usage.CacheReadInputTokens,
				)
				if hooks != nil && hooks.AfterTurn != nil {
					hooks.AfterTurn(turnNo, turnResult, nil)
				}
			},
			BeforeClientWrite: func(msgType coderws.MessageType, payload []byte) {
				if msgType == coderws.MessageText {
					if responseID := openAIWSPassthroughResponseID(payload); responseID != "" {
						activeResponseID.Store(responseID)
					}
				}
				if msgType == coderws.MessageText && openAIWSPassthroughIsTerminalOutput(payload) {
					turnLifecycle.beginTerminalWrite()
				}
			},
			AfterClientWrite: func(msgType coderws.MessageType, payload []byte, writeErr error) {
				if msgType == coderws.MessageText && writeErr == nil {
					eventType, _, _ := parseOpenAIWSEventEnvelope(payload)
					markOpenAIWSClientVisibleFailure(c, eventType, payload)
				}
				if msgType == coderws.MessageText && openAIWSPassthroughIsTerminalOutput(payload) {
					turnLifecycle.finishTerminalWrite(writeErr == nil, clientFrameConn.markTurnCompleted)
					if writeErr == nil {
						activeResponseID.Store("")
					}
				}
			},
			BeforeRelayCancel: func(exit openaiwsv2.RelayExit) {
				if context.Cause(ctx) != nil {
					return
				}
				status, reason, ok := openAIWSPassthroughRelayClientClose(exit, int(completedTurns.Load()))
				if !ok {
					return
				}
				// A raw upstream close while a response is in flight used to expose
				// only a close frame. Emit the Responses terminal failure first so
				// clients can settle the request and reconnect deterministically.
				if openAIWSPassthroughShouldEmitFailureEvent(exit) && turnLifecycle.hasInFlightTurn() {
					responseID, _ := activeResponseID.Load().(string)
					if eventBytes := buildOpenAIWSPassthroughFailureEvent(responseID, loadCapturedSessionModel()); eventBytes != nil {
						writeCtx, cancelWrite := context.WithTimeout(ctx, s.openAIWSWriteTimeout())
						_ = WriteCapturedWSClient(writeCtx, clientConn, coderws.MessageText, eventBytes)
						cancelWrite()
					}
				}
				streamengine.CloseWS(clientConn, status, reason)
			},
			BeforeWriteClient: func(msgType coderws.MessageType, payload []byte, wroteDownstream bool) error {
				if msgType != coderws.MessageText {
					return nil
				}
				eventType, _, _ := parseOpenAIWSEventEnvelope(payload)
				if (eventType == "error" || eventType == "response.failed") && hooks != nil && hooks.BeforeUpstreamFailure != nil {
					turnNo := turnOffset + int(completedTurns.Load()) + 1
					if err := hooks.BeforeUpstreamFailure(turnNo, payload, nil, wroteDownstream); err != nil {
						return err
					}
				}
				if eventType == "response.created" {
					failureAccountSideEffectsApplied = false
				}
				openAISafetyHit := false
				switch eventType {
				case "error", "response.failed":
					var cyberHit bool
					cyberHit, openAISafetyHit = markOpenAIWSV2PassthroughSafety(c, payload)
					if cyberHit {
						return nil
					}
				case "response.incomplete":
					MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payload, "")
				default:
					if IsOpenAIRefusalStreamEvent(eventType, payload) {
						MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payload, "")
					}
				}
				errCodeRaw, errTypeRaw, errMsgRaw := parseOpenAIWSErrorEventFields(payload)
				isPreOutputRateLimit := eventType == "error" && !wroteDownstream && isOpenAIWSRateLimitError(errCodeRaw, errTypeRaw, errMsgRaw)
				requestScopedCapacity := isOpenAIUpstreamCapacityShedEvent(payload)
				if (eventType == "error" || eventType == "response.failed") && !openAISafetyHit && !failureAccountSideEffectsApplied && !isPreOutputRateLimit && !requestScopedCapacity {
					failureAccountSideEffectsApplied = s.handleOpenAIWSFailureAccountSideEffects(ctx, account, loadCapturedSessionModel(), handshakeHeaders, payload)
				}
				if !wroteDownstream && requestScopedCapacity {
					logOpenAIWSV2Passthrough(
						"relay_capacity_shed_failover account_id=%d err_code=%s err_type=%s err_message=%s",
						account.ID,
						truncateOpenAIWSLogValue(errCodeRaw, openAIWSLogValueMaxLen),
						truncateOpenAIWSLogValue(errTypeRaw, openAIWSLogValueMaxLen),
						truncateOpenAIWSLogValue(errMsgRaw, openAIWSLogValueMaxLen),
					)
					return s.newOpenAIWSCapacityShedFailoverError(account, handshakeHeaders, payload, errMsgRaw)
				}
				if eventType != "error" {
					return nil
				}
				if wroteDownstream || !isOpenAIWSRateLimitError(errCodeRaw, errTypeRaw, errMsgRaw) {
					return nil
				}
				s.persistOpenAIWSRateLimitSignal(ctx, account, handshakeHeaders, payload, errCodeRaw, errTypeRaw, errMsgRaw, capturedSessionModel)
				logOpenAIWSV2Passthrough(
					"relay_rate_limit_failover account_id=%d err_code=%s err_type=%s err_message=%s",
					account.ID,
					truncateOpenAIWSLogValue(errCodeRaw, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(errTypeRaw, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(errMsgRaw, openAIWSLogValueMaxLen),
				)
				if completedTurns.Load() > 0 {
					return NewOpenAIWSClientCloseError(
						coderws.StatusTryAgainLater,
						"upstream rate limit exceeded; please reconnect",
						errors.New("later passthrough turn was rate limited before output"),
					)
				}
				return s.newOpenAIWSRateLimitFailoverError(account, handshakeHeaders, payload, errMsgRaw)
			},
			OnTrace: func(event openaiwsv2.RelayTraceEvent) {
				logOpenAIWSV2Passthrough(
					"relay_trace account_id=%d stage=%s direction=%s msg_type=%s bytes=%d graceful=%v wrote_downstream=%v err=%s",
					account.ID,
					truncateOpenAIWSLogValue(event.Stage, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(event.Direction, openAIWSLogValueMaxLen),
					truncateOpenAIWSLogValue(event.MessageType, openAIWSLogValueMaxLen),
					event.PayloadBytes,
					event.Graceful,
					event.WroteDownstream,
					truncateOpenAIWSLogValue(event.Error, openAIWSLogValueMaxLen),
				)
			},
		},
	})
	if cause := context.Cause(ctx); cause != nil {
		if isOpenAIWSSessionPreempted(ctx) {
			return errOpenAIWSSessionPreempted
		}
		status := coderws.StatusGoingAway
		reason := "websocket request canceled"
		if errors.Is(cause, ErrOpenAIWSIngressLeaseLost) {
			status = coderws.StatusTryAgainLater
			reason = "websocket ingress capacity lease lost; please reconnect"
		}
		streamengine.CloseWS(clientConn, status, reason)
		return NewOpenAIWSClientCloseError(status, reason, cause)
	}

	resultRequestModel, resultUpstreamModel := usageMeta.turnModels(relayResult.RequestModel)
	finalImageCount, finalImageSizes := imageTracker.Finish()
	result := &OpenAIForwardResult{
		RequestID: relayResult.RequestID,
		Usage: OpenAIUsage{
			InputTokens:              relayResult.Usage.InputTokens,
			OutputTokens:             relayResult.Usage.OutputTokens,
			CacheCreationInputTokens: relayResult.Usage.CacheCreationInputTokens,
			CacheCreation5mTokens:    relayResult.Usage.CacheCreation5mTokens,
			CacheCreation1hTokens:    relayResult.Usage.CacheCreation1hTokens,
			CacheReadInputTokens:     relayResult.Usage.CacheReadInputTokens,
			ImageOutputTokens:        relayResult.Usage.ImageOutputTokens,
		},
		Model:                         resultRequestModel,
		UpstreamModel:                 openAIWSDifferentModel(resultRequestModel, resultUpstreamModel),
		UpstreamResponseModel:         relayResult.ResponseModel,
		UpstreamResponseModelConflict: relayResult.ResponseModelConflict,
		UpstreamResponseServiceTier:   normalizeObservedOpenAIServiceTier(relayResult.ResponseServiceTier),
		ServiceTier:                   usageMeta.serviceTier.Load(),
		ReasoningEffort:               usageMeta.reasoningEffort.Load(),
		RequestedReasoningEffort:      usageMeta.requestedReasoningEffort.Load(),
		Stream:                        true,
		OpenAIWSMode:                  true,
		UpstreamTerminalEvent:         normalizeOpenAIWSTerminalEvent(relayResult.TerminalEventType),
		UpstreamHeaders:               buildWSUpstreamHeaders(handshakeHeaders, relayResult.RequestID),
		ResponseHeaders:               cloneHeader(handshakeHeaders),
		Duration:                      relayResult.Duration,
		FirstTokenMs:                  relayResult.FirstTokenMs,
		ImageCount:                    finalImageCount,
		ImageOutputSizes:              finalImageSizes,
	}

	turnCount := int(completedTurns.Load())
	if relayExit == nil {
		logOpenAIWSV2Passthrough(
			"relay_completed account_id=%d request_id=%s terminal_event=%s duration_ms=%d c2u_frames=%d u2c_frames=%d turns=%d",
			account.ID,
			truncateOpenAIWSLogValue(result.RequestID, openAIWSIDValueMaxLen),
			truncateOpenAIWSLogValue(relayResult.TerminalEventType, openAIWSLogValueMaxLen),
			result.Duration.Milliseconds(),
			relayResult.ClientToUpstreamFrames,
			relayResult.UpstreamToClientFrames,
			turnCount,
		)
		// 正常路径按 terminal 事件逐 turn 已回调；仅在零 turn 场景兜底回调一次。
		if turnCount == 0 && hooks != nil && hooks.AfterTurn != nil {
			if hooks.TurnStarted != nil {
				hooks.TurnStarted(turnOffset+1, time.Now().Add(-result.Duration))
			}
			hooks.AfterTurn(turnOffset+1, result, nil)
		}
		return nil
	}
	logOpenAIWSV2Passthrough(
		"relay_failed account_id=%d stage=%s wrote_downstream=%v err=%s duration_ms=%d c2u_frames=%d u2c_frames=%d turns=%d",
		account.ID,
		truncateOpenAIWSLogValue(relayExit.Stage, openAIWSLogValueMaxLen),
		relayExit.WroteDownstream,
		truncateOpenAIWSLogValue(relayErrorText(relayExit.Err), openAIWSLogValueMaxLen),
		result.Duration.Milliseconds(),
		relayResult.ClientToUpstreamFrames,
		relayResult.UpstreamToClientFrames,
		turnCount,
	)

	relayErr := relayExit.Err
	var firstOutputTimeoutErr *openAIWSPassthroughFirstOutputTimeoutError
	if errors.As(relayErr, &firstOutputTimeoutErr) {
		deadline := firstOutputTimeoutErr.deadline
		// The relay ran over the WebSocket transport, so a missing managed
		// proxy is an unknown route (http.DefaultClient), not a direct one.
		wsProxyID, wsProxyName := opsUpstreamWSProxyAttribution(account)
		failoverErr := s.newOpenAIFirstOutputTimeoutError(
			ctx,
			c,
			account,
			wsProxyID,
			wsProxyName,
			deadline.startedAt,
			deadline.requestModel,
			deadline.reasoningEffort,
			deadline.timeout,
			"websocket_first_semantic_output",
			handshakeHeaders,
		)
		if turnCount == 0 && !relayExit.WroteDownstream {
			relayErr = failoverErr
		} else {
			// The handler only retains the initial response.create across
			// account attempts. Replaying it after a later-turn timeout would
			// duplicate the first turn, so later turns end the client session.
			relayErr = NewOpenAIWSClientCloseError(
				coderws.StatusGoingAway,
				"upstream produced no semantic output; please reconnect",
				firstOutputTimeoutErr,
			)
		}
	}
	var activeTurnTimeoutErr *openAIWSPassthroughActiveTurnTimeoutError
	if errors.As(relayErr, &activeTurnTimeoutErr) {
		relayErr = NewOpenAIWSClientCloseError(
			coderws.StatusGoingAway,
			"upstream websocket read timeout; please reconnect",
			activeTurnTimeoutErr,
		)
	}
	if relayExit.Stage == "idle_timeout" {
		relayErr = NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"client websocket idle timeout",
			relayErr,
		)
	}
	turnErr := wrapOpenAIWSIngressTurnError(
		relayExit.Stage,
		relayErr,
		relayExit.WroteDownstream,
	)
	if hooks != nil && hooks.AfterTurn != nil {
		if hooks.TurnStarted != nil {
			hooks.TurnStarted(turnOffset+turnCount+1, time.Now().Add(-result.Duration))
		}
		hooks.AfterTurn(turnOffset+turnCount+1, nil, turnErr)
	}
	return turnErr
}

func openAIWSPassthroughRelayClientClose(exit openaiwsv2.RelayExit, completedTurns int) (coderws.StatusCode, string, bool) {
	var closeErr *OpenAIWSClientCloseError
	if errors.As(exit.Err, &closeErr) {
		return closeErr.StatusCode(), closeErr.Reason(), true
	}
	var activeTurnTimeoutErr *openAIWSPassthroughActiveTurnTimeoutError
	if errors.As(exit.Err, &activeTurnTimeoutErr) {
		return coderws.StatusGoingAway, "upstream websocket read timeout; please reconnect", true
	}
	var firstOutputTimeoutErr *openAIWSPassthroughFirstOutputTimeoutError
	if errors.As(exit.Err, &firstOutputTimeoutErr) {
		if completedTurns > 0 || exit.WroteDownstream {
			return coderws.StatusGoingAway, "upstream produced no semantic output; please reconnect", true
		}
		return 0, "", false
	}
	if !exit.Graceful && exit.Stage == "read_upstream" {
		return coderws.StatusInternalError, "upstream websocket proxy failed", true
	}
	return 0, "", false
}

// openAIWSPassthroughShouldEmitFailureEvent limits synthesized terminal
// events to unexpected upstream read failures. Client cancellation, policy
// closes, and graceful shutdown already have an intentional close path and
// must not receive a duplicate response.failed event. Upstream read timeouts
// are included because they terminate an in-flight response without a
// protocol terminal event.
func openAIWSPassthroughShouldEmitFailureEvent(exit openaiwsv2.RelayExit) bool {
	if exit.Graceful || exit.Stage != "read_upstream" {
		return false
	}
	var closeErr *OpenAIWSClientCloseError
	return !errors.As(exit.Err, &closeErr)
}

func openAIWSPassthroughResponseID(payload []byte) string {
	if responseID := strings.TrimSpace(gjson.GetBytes(payload, "response.id").String()); responseID != "" {
		return responseID
	}
	return strings.TrimSpace(gjson.GetBytes(payload, "response_id").String())
}

func buildOpenAIWSPassthroughFailureEvent(responseID, model string) []byte {
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		responseID = "resp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	response := map[string]any{
		"id":         responseID,
		"object":     "response",
		"created_at": time.Now().Unix(),
		"status":     "failed",
		"output":     []any{},
		"error": map[string]string{
			"code":    "upstream_error",
			"message": "upstream websocket disconnected before response.completed",
		},
	}
	if model = strings.TrimSpace(model); model != "" {
		response["model"] = model
	}
	payload, err := json.Marshal(map[string]any{
		"type":            "response.failed",
		"sequence_number": 0,
		"response":        response,
	})
	if err != nil {
		return nil
	}
	return payload
}

func markOpenAIWSV2PassthroughSafety(c *gin.Context, payload []byte) (cyberHit bool, safetyHit bool) {
	usage := OpenAIUsage{}
	parseOpenAIWSResponseUsageFromCompletedEvent(payload, &usage)
	if markOpenAICyberPolicyEvent(c, payload, http.StatusOK, &usage) {
		return true, false
	}
	return false, MarkOpenAIUpstreamSafetyEvent(c, http.StatusOK, payload, "")
}

func (s *OpenAIGatewayService) mapOpenAIWSPassthroughDialError(
	ctx context.Context,
	err error,
	statusCode int,
	handshakeHeaders http.Header,
) error {
	if err == nil {
		return nil
	}
	clientCanceled := isClientContextErrorMatch(ctx, nil, err)
	if !clientCanceled {
		err = normalizeNonClientCancelError(err)
	}
	wrappedErr := err
	var dialErr *openAIWSDialError
	if !errors.As(err, &dialErr) {
		var handshakeErr *openAIWSHandshakeError
		var responseBody []byte
		if errors.As(err, &handshakeErr) && handshakeErr != nil {
			responseBody = append([]byte(nil), handshakeErr.Body...)
		}
		wrappedErr = &openAIWSDialError{
			StatusCode:      statusCode,
			ResponseHeaders: cloneHeader(handshakeHeaders),
			ResponseBody:    responseBody,
			Err:             err,
		}
	}

	if clientCanceled {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return NewOpenAIWSClientCloseError(
			coderws.StatusTryAgainLater,
			"upstream websocket connect timeout",
			wrappedErr,
		)
	}
	if statusCode == http.StatusTooManyRequests {
		return NewOpenAIWSClientCloseError(
			coderws.StatusTryAgainLater,
			"upstream websocket is busy, please retry later",
			wrappedErr,
		)
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
		return NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream websocket authentication failed",
			wrappedErr,
		)
	}
	if statusCode >= http.StatusBadRequest && statusCode < http.StatusInternalServerError {
		return NewOpenAIWSClientCloseError(
			coderws.StatusPolicyViolation,
			"upstream websocket handshake rejected",
			wrappedErr,
		)
	}
	return fmt.Errorf("openai ws passthrough dial: %w", wrappedErr)
}

func openaiwsv2RelayMessageTypeName(msgType coderws.MessageType) string {
	switch msgType {
	case coderws.MessageText:
		return "text"
	case coderws.MessageBinary:
		return "binary"
	default:
		return fmt.Sprintf("unknown(%d)", msgType)
	}
}

func relayErrorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func openAIWSFirstTokenMsForLog(firstTokenMs *int) int {
	if firstTokenMs == nil {
		return -1
	}
	return *firstTokenMs
}

func logOpenAIWSV2Passthrough(format string, args ...any) {
	logger.LegacyPrintf(
		"service.openai_ws_v2",
		"[OpenAI WS v2 passthrough] %s "+format,
		append([]any{openaiWSV2PassthroughModeFields}, args...)...,
	)
}
