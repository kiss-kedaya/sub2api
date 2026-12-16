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

// hedgedRaceDelay is how long CallEndpoint waits on the primary healthy node
// before launching a hedged race against the next healthy endpoint for
// read-only hedge-safe methods. A var so tests can shrink it.
var hedgedRaceDelay = 250 * time.Millisecond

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

// CallBatch sends multiple read-only JSON-RPC requests in a single HTTP
// round-trip when a healthy endpoint supports JSON-RPC 2.0 batch arrays, and
// transparently falls back to individual Call requests otherwise (including
// when independent reference verification is enabled, any method is non-read-only,
// or the endpoint rejects/misformats batch payloads).
func (p *Pool) CallBatch(ctx context.Context, reqs []BatchRequest) ([]BatchResponse, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	if len(reqs) == 1 {
		res, err := p.Call(ctx, reqs[0].Method, reqs[0].Params)
		if err != nil {
			return []BatchResponse{{Error: err}}, err
		}
		return []BatchResponse{{Result: res}}, nil
	}

	p.mu.RLock()
	endpoints := append([]string(nil), p.endpoints...)
	policy := p.verification
	p.mu.RUnlock()
	if len(endpoints) == 0 {
		return nil, fmt.Errorf("no rpc endpoints configured")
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
		return p.callBatchFallback(ctx, reqs)
	}

	health := p.healthTracker()
	candidates := health.eligible(endpoints)
	if len(candidates) == 0 {
		return nil, fmt.Errorf("all rpc endpoints failed: %w", health.cooldownFailure(endpoints))
	}
	ordered := health.orderByLatency(candidates, p.next.Add(1)-1)

	batchCandidates := make([]string, 0, len(ordered))
	for _, ep := range ordered {
		if health.supportsBatch(ep) {
			batchCandidates = append(batchCandidates, ep)
		}
	}
	if len(batchCandidates) == 0 {
		return p.callBatchFallback(ctx, reqs)
	}

	for i, endpoint := range batchCandidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var maxWait time.Duration
		if i < len(batchCandidates)-1 {
			maxWait = rotationMaxWait
		}
		started := time.Now()
		responses, err := p.callBatchOne(ctx, endpoint, reqs, maxWait)
		if err == nil {
			health.succeed(endpoint)
			health.recordLatency(endpoint, time.Since(started))
			// Recover any individual transient/rate-limited sub-errors via normal
			// single-call failover so one soft item error never stalls a batch.
			for idx, item := range responses {
				if item.Error != nil && isTransientBatchItemError(item.Error) {
					if res, retryErr := p.Call(ctx, reqs[idx].Method, reqs[idx].Params); retryErr == nil {
						responses[idx] = BatchResponse{Result: res}
					}
				}
			}
			return responses, nil
		}
		if errors.Is(err, errBatchUnsupported) {
			health.noteBatchUnsupported(endpoint)
			continue
		}
		health.fail(endpoint, err)
	}

	return p.callBatchFallback(ctx, reqs)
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
			reason, limit := classifyRemoteDetail(message)
			out[idx] = BatchResponse{
				Error: &Failure{
					Kind: "remote", RPCCode: entry.Error.Code,
					Reason: reason, Message: message, Host: host, SpanLimit: limit,
				},
			}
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

// CallUnfilteredLogs executes a single fast-path unfiltered eth_getLogs call
// (topic0=Transfer only, no address topic filter). Rejections are intentionally
// NOT recorded into method-refusal or span-limit state so a node that supports
// address-filtered logs stays fully eligible for immediate sharded fallback.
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
	ordered := health.orderByLatency(candidates, p.next.Add(1)-1)
	var lastErr error
	for i, endpoint := range ordered {
		var maxWait time.Duration
		if i < len(ordered)-1 {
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
		// unfiltered refusals fall back to sharded mode without penalising the node.
		var failure *Failure
		if errors.As(err, &failure) && (failure.Kind == "transport" || failure.Quota || failure.Category() == CategoryAuthConfig) {
			health.fail(endpoint, err)
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, "", fmt.Errorf("unfiltered getLogs rejected: %w", lastErr)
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

	delay := hedgedRaceDelay
	if delay <= 0 {
		delay = 250 * time.Millisecond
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
