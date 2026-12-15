package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Upstream balance reads for an already-identified Sub2API / New API upstream
// must not surface a failure: the account list keeps the last successful value
// and the read is retried until it succeeds. This file holds the bounded retry
// used inside one probe round plus the helpers that decide how the next round
// is scheduled.
//
// Two constraints shape the design:
//
//   - A manual probe runs on the admin request path, so it must never sleep.
//     Only rounds marked by withUpstreamBalanceRetry may wait between attempts;
//     a manual probe records the attempt and lets the scheduler retry.
//   - Retrying must be bounded and cancellable. One round spends at most
//     upstreamBalanceRetryAttempts reads with 1s/3s/9s back-off, and the next
//     scheduled round retries again, so the read continues until the upstream
//     answers instead of looping forever inside a single call.
const (
	// upstreamBalanceRetryAttempts bounds the reads one round spends on an
	// identified upstream before the account is handed back to the scheduler.
	upstreamBalanceRetryAttempts = 3
	// upstreamBalanceRetrySurfaceFailureAfter is the number of consecutive failed
	// balance probe rounds before a recognised Sub2API upstream surfaces
	// status="failed" (while preserving its last successful data/timestamps)
	// instead of masking prolonged outages as "ok" or "pending".
	upstreamBalanceRetrySurfaceFailureAfter = 3
)

// The delays are variables so tests can shrink them; production always uses
// 1s, 3s, 9s for quick transient recovery, then steps up across sustained
// failed rounds so a permanently broken upstream never hogs every 1-minute
// due-scan cycle.
var (
	// upstreamBalanceRetryBaseDelay is the first back-off (1s, then 3s, 9s).
	upstreamBalanceRetryBaseDelay = time.Second
	// upstreamBalanceRetryMaxDelay caps the fast in-round retry back-off.
	upstreamBalanceRetryMaxDelay = 9 * time.Second
	// upstreamBalanceSustainedRetryDelays bounds inter-round retries once an
	// upstream fails more than upstreamBalanceRetrySurfaceFailureAfter rounds
	// in a row (1m -> 5m -> 15m -> 30m -> 1h).
	upstreamBalanceSustainedRetryDelays = []time.Duration{
		time.Minute,
		5 * time.Minute,
		15 * time.Minute,
		30 * time.Minute,
		time.Hour,
	}
	// upstreamBalanceRejectedKeyDelay is the initial back-off when the upstream
	// answered 401, 403 or 429; repeated rejections step up via
	// upstreamNewAPIAuthFailureBackoff (30m -> 2h -> 6h -> 24h) so rejected keys
	// do not trigger upstream IP bans.
	upstreamBalanceRejectedKeyDelay = time.Minute
)

// upstreamBalanceRetryDelay is the back-off before retry attempt (1-based):
// 1s, 3s, 9s, then capped at upstreamBalanceRetryMaxDelay.
func upstreamBalanceRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := upstreamBalanceRetryBaseDelay
	for i := 1; i < attempt; i++ {
		if delay >= upstreamBalanceRetryMaxDelay {
			return upstreamBalanceRetryMaxDelay
		}
		delay *= 3
	}
	if delay > upstreamBalanceRetryMaxDelay {
		return upstreamBalanceRetryMaxDelay
	}
	return delay
}

// upstreamBalanceRetryContextKey marks the probe rounds that are allowed to
// wait between balance read attempts. Manual probes run on the admin request
// path and are deliberately not marked.
type upstreamBalanceRetryContextKey struct{}

// withUpstreamBalanceRetry marks ctx as a background probe round.
func withUpstreamBalanceRetry(ctx context.Context) context.Context {
	return context.WithValue(ctx, upstreamBalanceRetryContextKey{}, true)
}

// upstreamBalanceRetryAllowed reports whether this round may sleep between
// balance read attempts.
func upstreamBalanceRetryAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(upstreamBalanceRetryContextKey{}).(bool)
	return allowed
}

// upstreamBalanceWait sleeps for delay unless ctx is cancelled first. It
// reports false when the round was cancelled, so Stop() never leaves a retry
// sleeping behind the service.
func upstreamBalanceWait(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// upstreamBalanceReadResult parses one balance read, or explains why it cannot
// be parsed. A transport failure and a non-2xx answer are failures even when
// the body happens to hold something JSON-shaped.
func upstreamBalanceReadResult(
	result upstreamBillingProbeHTTPResult,
	parse func([]byte) (map[string]any, error),
) (map[string]any, error) {
	if result.failure != "" {
		return nil, errors.New(result.failure)
	}
	if result.statusCode < 200 || result.statusCode >= 300 {
		return nil, fmt.Errorf("http status %d", result.statusCode)
	}
	if len(result.body) == 0 {
		return nil, errors.New("empty_response")
	}
	return parse(result.body)
}

// upstreamBalanceRead retries one recognised balance endpoint until it parses
// or the round budget is spent. A rejected key ends the round immediately: the
// upstream already answered, and repeating it is what gets an IP rate limited.
//
// attempts <= 1 performs a single read, which is what a manual probe uses so it
// never blocks the request thread. The caller must gate the retry on
// upstreamBalanceRetryAllowed as well.
func upstreamBalanceRead(
	ctx context.Context,
	attempts int,
	fetch func() upstreamBillingProbeHTTPResult,
	parse func([]byte) (map[string]any, error),
) (upstreamBillingProbeHTTPResult, map[string]any, bool) {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > upstreamBalanceRetryAttempts {
		attempts = upstreamBalanceRetryAttempts
	}
	var result upstreamBillingProbeHTTPResult
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 && !upstreamBalanceWait(ctx, upstreamBalanceRetryDelay(attempt-1)) {
			return result, nil, false
		}
		result = fetch()
		if upstreamProbeRejectedKey(result) {
			return result, nil, false
		}
		if data, err := upstreamBalanceReadResult(result, parse); err == nil {
			return result, data, true
		}
	}
	return result, nil, false
}

// upstreamBalanceReadReason names why a balance read produced no data. It uses
// the same vocabulary the probe snapshot already stores so the tooltip keeps
// explaining what happened without the account list showing a failure.
func upstreamBalanceReadReason(result upstreamBillingProbeHTTPResult) string {
	if result.failure != "" {
		return result.failure
	}
	switch {
	case result.statusCode == http.StatusNotFound || result.statusCode == http.StatusMethodNotAllowed:
		return "unsupported"
	case result.statusCode >= 300 && result.statusCode < 400:
		// fetchUpstreamProbeBodyFollowingRedirects only returns a 3xx response
		// when a redirect hop was refused (login page, cross-origin, scheme
		// downgrade, missing Location, or redirect limit exceeded), meaning the
		// endpoint is not serving a key-scoped JSON balance document.
		return "unsupported"
	case result.statusCode < 200 || result.statusCode >= 300:
		return "http_error"
	}
	return "invalid_response"
}

// upstreamBalanceRetryPendingSnapshot records a failed read of an identified
// Sub2API / New API upstream.
//
// For the first transient rounds (< upstreamBalanceRetrySurfaceFailureAfter),
// an earlier successful read stays "ok" (and a never-read account stays
// "pending") so short blips do not flash red in the account table. Once
// failures persist for >= upstreamBalanceRetrySurfaceFailureAfter consecutive
// rounds (or previous was already "failed"), the status surfaces as "failed"
// while still retaining the last successful data and timestamps so operators
// see both the retained value and the exact failure reason / last attempt time.
func upstreamBalanceRetryPendingSnapshot(
	previous *UpstreamBalanceSnapshot,
	now time.Time,
	statusCode int,
	reason string,
) *UpstreamBalanceSnapshot {
	retryCount := 1
	if previous != nil && previous.RetryCount > 0 {
		retryCount = previous.RetryCount + 1
	}
	snapshot := &UpstreamBalanceSnapshot{
		Status:        UpstreamBillingProbeStatusPending,
		LastAttemptAt: now,
		HTTPStatus:    statusCode,
		LastError:     reason,
		RetryCount:    retryCount,
	}
	if previous == nil {
		return snapshot
	}
	snapshot.Data = previous.Data
	snapshot.ReceivedAt = previous.ReceivedAt
	snapshot.FreshUntil = previous.FreshUntil
	snapshot.Source = previous.Source
	if previous.Status == UpstreamBillingProbeStatusFailed || retryCount >= upstreamBalanceRetrySurfaceFailureAfter {
		snapshot.Status = UpstreamBillingProbeStatusFailed
	} else if previous.Status == UpstreamBillingProbeStatusOK {
		snapshot.Status = UpstreamBillingProbeStatusOK
	}
	return snapshot
}

// upstreamBalanceRetryNextDelay is the cadence the next scheduled round should
// use for an account whose balance read is still failing. Early transient
// rounds retry quickly (1s, 3s, 9s); sustained failures back off up to 1h (or
// 24h for repeated 401/403/429 rejections) so broken upstreams do not starve
// the bounded due-probe queue or trigger upstream IP bans.
func upstreamBalanceRetryNextDelay(previous *UpstreamBalanceSnapshot, rejectedKey bool) time.Duration {
	attempt := 1
	if previous != nil && previous.RetryCount > 0 {
		attempt = previous.RetryCount + 1
	}
	if rejectedKey {
		if attempt <= 1 {
			return upstreamBalanceRejectedKeyDelay
		}
		return upstreamNewAPIAuthFailureBackoff(attempt - 1)
	}
	if attempt <= upstreamBalanceRetrySurfaceFailureAfter {
		return upstreamBalanceRetryDelay(attempt)
	}
	tier := attempt - upstreamBalanceRetrySurfaceFailureAfter - 1
	if tier < 0 {
		tier = 0
	}
	if tier >= len(upstreamBalanceSustainedRetryDelays) {
		tier = len(upstreamBalanceSustainedRetryDelays) - 1
	}
	return upstreamBalanceSustainedRetryDelays[tier]
}
