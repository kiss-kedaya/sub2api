package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// hedgedRaceDelay is the stall-escape threshold before CallEndpoint launches a
// backup request to ordered[1] on a hung primary. Kept high (3s) so routine
// healthy reads (including occasional latency spikes) strictly issue 1 upstream
// request and NEVER double-spend RPC quota, while truly hung 15s blackhole
// nodes still fail over rapidly. A var so tests can shrink it.
var hedgedRaceDelay = 3 * time.Second

// hedgedGetLogsRaceDelay is the stall-escape threshold for heavier eth_getLogs
// queries so routine log responses never double-spend provider quota, while
// genuinely stalled 15s blackhole nodes still fail over promptly.
var hedgedGetLogsRaceDelay = 5 * time.Second

// BatchRequest describes one JSON-RPC call inside Pool.CallBatch.
type BatchRequest struct {
	Method string
	Params any
}

// BatchResponse holds the matched result or error of one entry in CallBatch.
type BatchResponse struct {
	Result json.RawMessage
	Error  error
}

type rpcBatchWireResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// errBatchUnsupported indicates an endpoint rejected a JSON-RPC batch array or
// answered with a non-batch / malformed batch payload. CallBatch marks the
// endpoint batch-unsupported without cooling it down as unhealthy and falls
// back transparently to single-request calls.
var errBatchUnsupported = errors.New("rpc endpoint does not support json-rpc batch")

// errUnfilteredUnsupported indicates every eligible endpoint is currently
// remembered as rejecting or truncating unfiltered topic0-only eth_getLogs.
var errUnfilteredUnsupported = errors.New("rpc endpoints do not support unfiltered getLogs")

// CallBatch sends multiple read-only JSON-RPC requests in a single HTTP
// round-trip when a healthy endpoint supports JSON-RPC 2.0 batch arrays, and
// transparently falls back to individual Call requests otherwise (including
// when independent reference verification is enabled, any method is non-read-only,
// or the endpoint rejects/misformats batch payloads).
func (p *Pool) CallBatch(ctx context.Context, reqs []BatchRequest) ([]BatchResponse, error) {
	resps, _, err := p.CallBatchEndpoint(ctx, reqs)
	return resps, err
}

// CallBatchEndpoint behaves like CallBatch and also returns the single endpoint
// that answered the batch (or empty string if individual fallback calls ran
// across potentially distinct endpoints).
func (p *Pool) CallBatchEndpoint(ctx context.Context, reqs []BatchRequest) ([]BatchResponse, string, error) {
	if len(reqs) == 0 {
		return nil, "", nil
	}
	if len(reqs) == 1 {
		res, ep, err := p.CallEndpoint(ctx, reqs[0].Method, reqs[0].Params)
		if err != nil {
			return []BatchResponse{{Error: err}}, "", err
		}
		return []BatchResponse{{Result: res}}, ep, nil
	}

	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	policy := p.verification
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return nil, "", fmt.Errorf("no rpc endpoints configured")
	}

	// Preserve strict per-method security semantics:
	// - Non-read-only methods never share pooled/batch connections.
	// - Independent verification pools must run reference quorum per call.
	canBatch := true
	for _, r := range reqs {
		if !isReadOnlyMethod(r.Method) || (policy != nil && needsIndependentEvidence(r.Method)) {
			canBatch = false
			break
		}
	}
	if !canBatch {
		resps, err := p.callBatchFallback(ctx, reqs)
		return resps, "", err
	}

	health := p.healthTracker()
	candidates := health.eligible(endpoints)
	if len(candidates) == 0 {
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", health.cooldownFailure(endpoints))
	}
	ordered := health.orderByLatency(candidates)

	batchCandidates := make([]string, 0, len(ordered))
	for _, ep := range ordered {
		if health.supportsBatch(ep) {
			batchCandidates = append(batchCandidates, ep)
		}
	}
	if len(batchCandidates) == 0 {
		resps, err := p.callBatchFallback(ctx, reqs)
		return resps, "", err
	}

	for i, endpoint := range batchCandidates {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		var maxWait time.Duration
		if i < len(batchCandidates)-1 {
			maxWait = rotationMaxWait
		}
		started := time.Now()
		responses, err := p.callBatchOne(ctx, endpoint, reqs, maxWait)
		if err == nil {
			// Guard against fast-error route poisoning (C5): if HTTP 200 returned
			// all-error or any node-level unhealthy JSON-RPC error (auth/quota/
			// rate-limit/internal/server error), NEVER reward the endpoint with
			// succeed/recordLatency — cool it down and fail over to the next peer.
			if nodeErr := batchNodeHealthFailure(responses); nodeErr != nil {
				failErr := nodeErr
				if endpointCooldown(failErr) <= 0 {
					// Ensure HTTP-200 JSON-RPC internal/server/all-error batch failures
					// always trigger transient endpoint cooldown instead of returning 0.
					tf := NewTransportFailure(nodeErr)
					tf.Host = endpointHost(endpoint)
					failErr = tf
				}
				health.fail(endpoint, failErr)
				continue
			}
			health.succeed(endpoint)
			health.recordLatency(endpoint, time.Since(started))
			// Recover any remaining isolated soft item error via normal single-call failover.
			singleEndpoint := endpoint
			for idx, item := range responses {
				if item.Error != nil && isTransientBatchItemError(item.Error) {
					if res, ep, retryErr := p.CallEndpoint(ctx, reqs[idx].Method, reqs[idx].Params); retryErr == nil {
						responses[idx] = BatchResponse{Result: res}
						if ep != singleEndpoint {
							singleEndpoint = ""
						}
					}
				}
			}
			return responses, singleEndpoint, nil
		}
		if errors.Is(err, errBatchUnsupported) {
			health.noteBatchUnsupported(endpoint)
			continue
		}
		health.fail(endpoint, err)
	}

	resps, err := p.callBatchFallback(ctx, reqs)
	return resps, "", err
}

// batchNodeHealthFailure detects HTTP-200 JSON-RPC batch responses that signal
// an unhealthy/auth/quota/rate-limited/broken endpoint rather than an isolated
// deterministic sub-call error (such as an unsupported optional "safe" tag on
// an otherwise healthy receipt/block batch).
func batchNodeHealthFailure(responses []BatchResponse) error {
	if len(responses) == 0 {
		return nil
	}
	errCount := 0
	var firstErr error
	var nodeErr error
	for _, item := range responses {
		if item.Error == nil {
			continue
		}
		errCount++
		if firstErr == nil {
			firstErr = item.Error
		}
		if isNodeHealthBatchItemError(item.Error) && nodeErr == nil {
			nodeErr = item.Error
		}
	}
	if nodeErr != nil {
		return nodeErr
	}
	if errCount == len(responses) {
		return firstErr
	}
	return nil
}

func isNodeHealthBatchItemError(err error) bool {
	var failure *Failure
	if !errors.As(err, &failure) {
		return false
	}
	if failure.Quota || failure.Category() == CategoryAuthConfig || failure.Kind == "response" || failure.Kind == "transport" {
		return true
	}
	if failure.Kind == "remote" {
		switch failure.RPCCode {
		case 429, -32005, -32603, -32000:
			return true
		}
		if failure.Reason == "rate limited" || failure.Reason == "unauthorized" || failure.Reason == "forbidden" {
			return true
		}
	}
	return false
}

func isTransientBatchItemError(err error) bool {
	var failure *Failure
	if !errors.As(err, &failure) || failure.Quota {
		return false
	}
	if failure.IsTransient() {
		return true
	}
	return failure.Kind == "remote" && (failure.RPCCode == 429 || failure.RPCCode == -32005 || failure.Reason == "rate limited")
}

func (p *Pool) callBatchFallback(ctx context.Context, reqs []BatchRequest) ([]BatchResponse, error) {
	out := make([]BatchResponse, len(reqs))
	// Run read-only fallback calls concurrently (bounded to 4) so even
	// batch-disabled providers pay ~1 RTT instead of N serial RTTs.
	allReadOnly := true
	for _, r := range reqs {
		if !isReadOnlyMethod(r.Method) {
			allReadOnly = false
			break
		}
	}
	if !allReadOnly || len(reqs) <= 1 {
		var firstErr error
		for i, r := range reqs {
			res, err := p.Call(ctx, r.Method, r.Params)
			out[i] = BatchResponse{Result: res, Error: err}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return out, firstErr
	}
	workers := min(len(reqs), 4)
	jobs := make(chan int, len(reqs))
	for i := range reqs {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				res, err := p.Call(ctx, reqs[idx].Method, reqs[idx].Params)
				out[idx] = BatchResponse{Result: res, Error: err}
			}
		}()
	}
	wg.Wait()
	var firstErr error
	for _, item := range out {
		if item.Error != nil {
			firstErr = item.Error
			break
		}
	}
	return out, firstErr
}

func (p *Pool) callBatchOne(ctx context.Context, endpoint string, reqs []BatchRequest, maxWait time.Duration) ([]BatchResponse, error) {
	if err := p.ensureEndpointChainVerified(ctx, endpoint, maxWait); err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, perEndpointCallTimeout)
	defer cancel()
	ctx = callCtx
	host := endpointHost(endpoint)
	if throttle := ThrottleFor(endpoint); throttle != nil {
		if err := throttle.WaitBounded(ctx, maxWait); err != nil {
			if errors.Is(err, errLocalRateLimit) {
				return nil, &Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Host: host, Throttled: true}
			}
			failure := NewTransportFailure(err)
			failure.Host = host
			return nil, failure
		}
	}
	wire := make([]rpcRequest, len(reqs))
	for i, r := range reqs {
		wire[i] = rpcRequest{
			JSONRPC: "2.0",
			ID:      i + 1,
			Method:  r.Method,
			Params:  r.Params,
		}
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, &Failure{Kind: "request", Host: host}
	}
	// Batch calls only contain read-only methods (enforced by CallBatch).
	resp, err := p.post(ctx, endpoint, body, "eth_batch", maxWait)
	switch {
	case err == nil:
	case errors.Is(err, errBuildRequest):
		return nil, &Failure{Kind: "request", Host: host}
	case errors.Is(err, errLocalRateLimit):
		return nil, &Failure{Kind: "http", HTTPStatus: http.StatusTooManyRequests, Host: host, Throttled: true}
	default:
		failure := NewTransportFailure(err)
		failure.Host = host
		return nil, failure
	}
	defer closeBody(resp.Body)
	if resp.StatusCode != http.StatusOK {
		// Providers that disable JSON-RPC batching commonly answer 400/405/415/422.
		// Treat those as batch-unsupported so we seamlessly fall back without
		// falsely cooling down a healthy node.
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
			return nil, errBatchUnsupported
		}
		failure := &Failure{Kind: "http", HTTPStatus: resp.StatusCode, Host: host}
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		switch resp.StatusCode {
		case http.StatusPaymentRequired, http.StatusRequestEntityTooLarge,
			http.StatusTooManyRequests, http.StatusServiceUnavailable:
			annotateFromErrorBody(failure, errBody)
		}
		if resp.StatusCode == http.StatusPaymentRequired {
			failure.Quota = true
		}
		return nil, failure
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		failure := NewTransportFailure(err)
		failure.Host = host
		return nil, failure
	}
	if len(raw) > maxResponseBytes {
		return nil, errBatchUnsupported
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		// Single-object error (e.g. -32600 "batch requests not supported") or
		// non-array reply: mark endpoint batch-unsupported and fall back cleanly.
		return nil, errBatchUnsupported
	}
	var decoded []rpcBatchWireResponse
	if err := json.Unmarshal(trimmed, &decoded); err != nil || len(decoded) != len(reqs) {
		return nil, errBatchUnsupported
	}
	out := make([]BatchResponse, len(reqs))
	seen := make([]bool, len(reqs))
	for _, entry := range decoded {
		id, ok := parseBatchResponseID(entry.ID, len(reqs))
		if !ok || seen[id-1] {
			return nil, errBatchUnsupported
		}
		seen[id-1] = true
		idx := id - 1
		if entry.Error != nil {
			// -32600 Invalid Request on a batch entry typically means batch unsupported.
			if entry.Error.Code == -32600 {
				return nil, errBatchUnsupported
			}
			message := truncateNodeMessage(entry.Error.Message)
			reason, limit, topicLimit := classifyRemoteDetails(message)
			f := &Failure{
				Kind: "remote", RPCCode: entry.Error.Code,
				Reason: reason, Message: message, Host: host, SpanLimit: limit, TopicLimit: topicLimit,
			}
			annotateFromErrorBody(f, []byte(entry.Error.Message))
			out[idx] = BatchResponse{Error: f}
			continue
		}
		if reqs[idx].Method == "eth_getLogs" && !validLogsResult(entry.Result) {
			out[idx] = BatchResponse{Error: &Failure{Kind: "response", Host: host}}
			continue
		}
		out[idx] = BatchResponse{Result: entry.Result}
	}
	return out, nil
}

func parseBatchResponseID(raw json.RawMessage, maxID int) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	var id int
	if err := json.Unmarshal(trimmed, &id); err == nil {
		return id, id >= 1 && id <= maxID
	}
	return 0, false
}

// NoteUnfilteredUnsupported records that endpoint rejected or potentially
// truncated an unfiltered eth_getLogs query so subsequent scans skip directly
// to sharded address batches until unfilteredUnsupportedTTL expires.
func (p *Pool) NoteUnfilteredUnsupported(endpoint string) {
	if p == nil || endpoint == "" {
		return
	}
	p.healthTracker().noteUnfilteredUnsupported(endpoint)
}

// CallUnfilteredLogs executes a single fast-path unfiltered eth_getLogs call
// (topic0=Transfer only, no address topic filter). Rejections are intentionally
// NOT recorded into method-refusal or span-limit state so a node that supports
// address-filtered logs stays fully eligible for immediate sharded fallback,
// while remembering unfiltered-refusing endpoints for unfilteredUnsupportedTTL.
func (p *Pool) CallUnfilteredLogs(ctx context.Context, params any) (json.RawMessage, string, error) {
	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	policy := p.verification
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return nil, "", fmt.Errorf("no rpc endpoints configured")
	}
	health := p.healthTracker()
	span, hasSpan := getLogsSpan("eth_getLogs", params)
	candidates, splitLimit, splitRequired := health.candidatesForCall(endpoints, "eth_getLogs", span, hasSpan)
	if splitRequired {
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", rangeLimitFailure(splitLimit))
	}
	if len(candidates) == 0 {
		return nil, "", fmt.Errorf("all rpc endpoints failed: %w", health.cooldownFailure(endpoints))
	}
	ordered := health.orderByLatency(candidates)
	unfilteredCandidates := make([]string, 0, len(ordered))
	for _, ep := range ordered {
		if health.supportsUnfiltered(ep) {
			unfilteredCandidates = append(unfilteredCandidates, ep)
		}
	}
	if len(unfilteredCandidates) == 0 {
		return nil, "", errUnfilteredUnsupported
	}
	var lastErr error
	for i, endpoint := range unfilteredCandidates {
		var maxWait time.Duration
		if i < len(unfilteredCandidates)-1 {
			maxWait = rotationMaxWait
		}
		started := time.Now()
		result, err := p.callOneBounded(ctx, endpoint, "eth_getLogs", params, maxWait)
		if err == nil && policy != nil && needsIndependentEvidence("eth_getLogs") {
			result, err = p.verifyIndependentEvidence(ctx, policy, endpoint, "eth_getLogs", params, result)
		}
		if err == nil {
			health.succeed(endpoint)
			health.noteMethodSuccess(endpoint, "eth_getLogs")
			health.recordLatency(endpoint, time.Since(started))
			return result, endpoint, nil
		}
		// Only record transport/auth/quota failures into health; query-size and
		// unfiltered refusals mark unfilteredUnsupportedTTL without penalising sharded mode.
		var failure *Failure
		if errors.As(err, &failure) {
			if failure.Kind == "transport" || failure.Quota || failure.Category() == CategoryAuthConfig {
				health.fail(endpoint, err)
			} else if isUnfilteredRefusal(failure) {
				health.noteUnfilteredUnsupported(endpoint)
			}
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, "", fmt.Errorf("unfiltered getLogs rejected: %w", lastErr)
}

func isUnfilteredRefusal(f *Failure) bool {
	if f == nil || f.Throttled || f.Quota || f.HTTPStatus == http.StatusTooManyRequests || f.RPCCode == 429 || f.Reason == "rate limited" {
		return false
	}
	switch f.Kind {
	case "response":
		return true
	case "http":
		return f.HTTPStatus == http.StatusBadRequest ||
			f.HTTPStatus == http.StatusRequestEntityTooLarge ||
			f.HTTPStatus == http.StatusUnprocessableEntity
	case "remote":
		return true
	}
	return false
}

type hedgeAttemptResult struct {
	slot     int
	endpoint string
	result   json.RawMessage
	err      error
	elapsed  time.Duration
}

// raceHedgedPair runs candidates[0] immediately and, if it does not finish
// within hedgedRaceDelay, launches a hedged call to candidates[1]. The first
// successful result immediately cancels the slower sibling's context so
// 15-second blackhole nodes never stall the pool.
func (p *Pool) raceHedgedPair(
	ctx context.Context,
	policy *verificationPolicy,
	health *endpointHealthTracker,
	primary, secondary string,
	primaryMaxWait, secondaryMaxWait time.Duration,
	delay time.Duration,
	method string,
	params any,
) (winRes json.RawMessage, winEndpoint string, ok bool, failures []hedgeAttemptResult) {
	ctx0, cancel0 := context.WithCancel(ctx)
	defer cancel0()
	ctx1, cancel1 := context.WithCancel(ctx)
	defer cancel1()

	ch := make(chan hedgeAttemptResult, 2)
	launch := func(slot int, attemptCtx context.Context, endpoint string, maxWait time.Duration) {
		go func() {
			started := time.Now()
			res, err := p.callOneBounded(attemptCtx, endpoint, method, params, maxWait)
			if err == nil && policy != nil && needsIndependentEvidence(method) {
				res, err = p.verifyIndependentEvidence(attemptCtx, policy, endpoint, method, params, res)
			}
			ch <- hedgeAttemptResult{
				slot:     slot,
				endpoint: endpoint,
				result:   res,
				err:      err,
				elapsed:  time.Since(started),
			}
		}()
	}

	launch(0, ctx0, primary, primaryMaxWait)

	if delay <= 0 {
		delay = 3 * time.Second
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()

	// Phase 1: wait for primary or hedge timer.
	select {
	case r0 := <-ch:
		if r0.err == nil {
			health.succeed(r0.endpoint)
			health.noteMethodSuccess(r0.endpoint, method)
			health.recordLatency(r0.endpoint, r0.elapsed)
			return r0.result, r0.endpoint, true, nil
		}
		// Primary failed fast before hedge timer fired: immediately try secondary
		// synchronously on the remaining candidate path without paying hedge delay.
		return nil, "", false, []hedgeAttemptResult{r0}
	case <-timer.C:
		// Primary exceeded hedgedRaceDelay: launch secondary concurrently!
	case <-ctx.Done():
		cancel0()
		return nil, "", false, []hedgeAttemptResult{{slot: 0, endpoint: primary, err: NewTransportFailure(ctx.Err())}}
	}

	launch(1, ctx1, secondary, secondaryMaxWait)

	// Phase 2: wait for first success or both failures.
	var failed []hedgeAttemptResult
	for received := 0; received < 2; received++ {
		select {
		case r := <-ch:
			if r.err == nil {
				if r.slot == 0 {
					cancel1()
				} else {
					cancel0()
					// Primary lost the hedge race to a faster secondary; record a slow
					// EWMA latency penalty so subsequent calls prefer the faster peer.
					penalty := max(delay*2, r.elapsed+delay)
					health.recordLatency(primary, penalty)
				}
				for _, f := range failed {
					health.fail(f.endpoint, f.err)
					health.noteMethodFailure(f.endpoint, method, f.err)
				}
				health.succeed(r.endpoint)
				health.noteMethodSuccess(r.endpoint, method)
				health.recordLatency(r.endpoint, r.elapsed)
				return r.result, r.endpoint, true, nil
			}
			failed = append(failed, r)
		case <-ctx.Done():
			cancel0()
			cancel1()
			if len(failed) == 0 {
				failed = append(failed, hedgeAttemptResult{slot: 0, endpoint: primary, err: NewTransportFailure(ctx.Err())})
			}
			return nil, "", false, failed
		}
	}
	return nil, "", false, failed
}
