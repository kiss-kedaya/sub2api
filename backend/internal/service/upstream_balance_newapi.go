package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	upstreamNewAPIMinInterval        = time.Minute + time.Second
	upstreamNewAPILocalDeferralDelay = 65 * time.Second
	upstreamNewAPIStatusFailureTTL   = 5 * time.Minute
)

// upstreamNewAPIIsLocalDeferral reports whether result came from this process's
// per-site 61s pacing budget rather than an upstream HTTP error.
func upstreamNewAPIIsLocalDeferral(result upstreamBillingProbeHTTPResult) bool {
	return result.statusCode == 0 && result.failure == "rate_limited"
}

// upstreamNewAPIAuthFailureBackoff bounds retries for New API 401/403
// rejections (30m -> 2h -> 6h -> 24h) instead of permanently stopping probes.
func upstreamNewAPIAuthFailureBackoff(retryCount int) time.Duration {
	switch {
	case retryCount <= 1:
		return 30 * time.Minute
	case retryCount == 2:
		return 2 * time.Hour
	case retryCount == 3:
		return 6 * time.Hour
	default:
		return 24 * time.Hour
	}
}

type upstreamNewAPIStatusCacheEntry struct {
	result    upstreamBillingProbeHTTPResult
	expiresAt time.Time
}

type upstreamNewAPICachedRead struct {
	mu       sync.Mutex
	key      [32]byte
	next     time.Time
	result   upstreamBillingProbeHTTPResult
	failures int
	done     chan struct{}
}

// upstreamNewAPIResponseIdentity includes the effective route, not just the
// stored proxy ID: editing a proxy or header can select a different wallet.
func upstreamNewAPIResponseIdentity(a *Account, target upstreamBillingProbeTarget, base string, public bool) [32]byte {
	identity := upstreamBillingProbeIdentity(a)
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	if target.apiKey != "" {
		headers.Set("Authorization", "Bearer "+target.apiKey)
	}
	a.ApplyHeaderOverrides(context.Background(), headers)
	if public {
		headers.Del("Authorization")
		delete(identity, "api_key")
		delete(identity, credKeyHeaderOverrides)
		delete(identity, credKeyHeaderOverrideEnabled)
	}
	identity["effective_headers"] = headers
	identity["effective_proxy"] = target.proxyURL
	identity["effective_base"] = base
	raw, _ := json.Marshal(identity)
	return sha256.Sum256(raw)
}

// upstreamNewAPIPublicWalletRoute hashes the effective non-key route (site root,
// non-Authorization effective headers, and actual proxy URL). Two individually
// proven keys of the same user on the same site & route share this identity while
// different tenants (routing headers) or different proxies remain isolated.
func upstreamNewAPIPublicWalletRoute(a *Account, target upstreamBillingProbeTarget, base string) [32]byte {
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	if target.apiKey != "" {
		headers.Set("Authorization", "Bearer "+target.apiKey)
	}
	a.ApplyHeaderOverrides(context.Background(), headers)
	headers.Del("Authorization")
	siteRoot := upstreamSiteRootURL(base, "/")
	if canonical := canonicalAccountOpsSite(siteRoot); canonical != "" {
		siteRoot = canonical
	}
	identity := map[string]any{
		"site_root":         siteRoot,
		"effective_headers": headers,
		"effective_proxy":   target.proxyURL,
	}
	raw, _ := json.Marshal(identity)
	return sha256.Sum256(raw)
}

// fetchNewAPIBalance shares one IP budget per site. A local deferral carries no
// HTTP status, so unknown sites can still try their working billing protocol.
func (s *UpstreamBillingProbeService) fetchNewAPIBalance(ctx context.Context, a *Account, target upstreamBillingProbeTarget, base string) upstreamBillingProbeHTTPResult {
	site := upstreamSiteRootURL(base, "/")
	entry, _ := s.balanceCache.LoadOrStore(site, &upstreamNewAPICachedRead{})
	cached, ok := entry.(*upstreamNewAPICachedRead)
	if !ok {
		return upstreamBillingProbeHTTPResult{failure: "request_failed"}
	}
	key := upstreamNewAPIResponseIdentity(a, target, base, false)
	for {
		if ctx.Err() != nil {
			return upstreamBillingProbeHTTPResult{failure: "request_failed"}
		}
		cached.mu.Lock()
		now := s.currentTime()
		if cached.done != nil {
			done, same := cached.done, key == cached.key
			cached.mu.Unlock()
			if !same {
				return upstreamBillingProbeHTTPResult{failure: "rate_limited"}
			}
			select {
			case <-ctx.Done():
				return upstreamBillingProbeHTTPResult{failure: "request_failed"}
			case <-done:
				continue
			}
		}
		if now.Before(cached.next) {
			result := upstreamBillingProbeHTTPResult{failure: "rate_limited"}
			if key == cached.key {
				result = cached.result
			}
			cached.mu.Unlock()
			return result
		}
		// Reserve before I/O so peers cannot spend the same site's budget.
		cached.key, cached.next, cached.done = key, now.Add(upstreamNewAPIMinInterval), make(chan struct{})
		cached.mu.Unlock()
		completed := false
		defer func() {
			cached.mu.Lock()
			defer cached.mu.Unlock()
			if !completed {
				// A recovered transport panic must never publish an older success.
				cached.result = upstreamBillingProbeHTTPResult{failure: "request_failed"}
			}
			close(cached.done)
			cached.done = nil
		}()

		result := s.fetchUpstreamProbeBodyFollowingRedirects(ctx, a, target, upstreamSiteRootURL(base, upstreamNewAPIUsagePath), upstreamKindProbeMaxBodyBytes)
		cached.mu.Lock()
		delay := upstreamNewAPIMinInterval
		if result.failure != "" || result.statusCode >= 500 || result.statusCode == http.StatusTooManyRequests {
			cached.failures++
			for i := 1; i < cached.failures && delay < 20*time.Minute; i++ {
				delay *= 2
			}
		} else {
			cached.failures = 0
		}
		if requested := retryAfter(result.header, now); requested > delay {
			delay = requested
		}
		result.observedAt = now
		cached.result, cached.next = result, now.Add(delay)
		completed = true
		cached.mu.Unlock()
		return result
	}
}

// upstreamNewAPIStatusHasEvidence reports whether a /api/status response is a
// genuine New API / One API status document worth long-lived caching. HTTP 200
// HTML maintenance pages, WAF challenges, or non-status JSON envelopes must
// use the short negative TTL instead of poisoning the cache for the process
// lifetime.
func upstreamNewAPIStatusHasEvidence(result upstreamBillingProbeHTTPResult) bool {
	if !upstreamProbeAnswered(result) {
		return false
	}
	_, ok := upstreamNewAPIStatusEvidence(result.body)
	return ok
}

// newAPIStatus is public metadata. Cache it per effective route, without the key;
// each waiter can cancel without being held by another caller's network I/O.
// Valid New API / One API status documents stay cached; failures and non-status
// responses use a short TTL so transient outages recover without restarting.
func (s *UpstreamBillingProbeService) newAPIStatus(ctx context.Context, a *Account, target upstreamBillingProbeTarget, base string) upstreamBillingProbeHTTPResult {
	id := upstreamNewAPIResponseIdentity(a, target, base, true)
	loadCached := func() (upstreamBillingProbeHTTPResult, bool) {
		raw, ok := s.statusCache.Load(id)
		if !ok {
			return upstreamBillingProbeHTTPResult{}, false
		}
		entry, ok := raw.(upstreamNewAPIStatusCacheEntry)
		if !ok {
			return upstreamBillingProbeHTTPResult{}, false
		}
		if !entry.expiresAt.IsZero() && !s.currentTime().Before(entry.expiresAt) {
			return upstreamBillingProbeHTTPResult{}, false
		}
		return entry.result, true
	}
	if cached, ok := loadCached(); ok {
		return cached
	}
	if ctx.Err() != nil {
		return upstreamBillingProbeHTTPResult{failure: "request_failed"}
	}
	pending := s.probeGroup.DoChan(fmt.Sprintf("status:%x", id), func() (any, error) {
		if cached, ok := loadCached(); ok {
			return cached, nil
		}
		public := target
		public.apiKey = ""
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), upstreamBillingProbeRequestTimeout)
		defer cancel()
		result := s.fetchUpstreamProbeBody(fetchCtx, a, public, upstreamSiteRootURL(base, upstreamNewAPIStatusPath), upstreamKindProbeMaxBodyBytes)
		entry := upstreamNewAPIStatusCacheEntry{result: result}
		if !upstreamNewAPIStatusHasEvidence(result) {
			entry.expiresAt = s.currentTime().Add(upstreamNewAPIStatusFailureTTL)
		}
		s.statusCache.Store(id, entry)
		return result, nil
	})
	select {
	case <-ctx.Done():
		return upstreamBillingProbeHTTPResult{failure: "request_failed"}
	case value := <-pending:
		result, _ := value.Val.(upstreamBillingProbeHTTPResult)
		return result
	}
}

func (s *UpstreamBillingProbeService) parseNewAPIBalance(ctx context.Context, a *Account, target upstreamBillingProbeTarget, base string, body []byte) (map[string]any, error) {
	status := s.newAPIStatus(ctx, a, target, base)
	ratio := 0.0
	if upstreamProbeAnswered(status) {
		var response struct {
			Data struct {
				QuotaPerUnit *float64 `json:"quota_per_unit"`
			} `json:"data"`
		}
		if err := json.Unmarshal(status.body, &response); err == nil {
			if n, ok := finiteUpstreamBalanceNumber(response.Data.QuotaPerUnit); ok && n > 0 {
				ratio = n
			}
		}
	}
	data, err := parseUpstreamNewAPIUsageResponse(body, ratio)
	if err == nil {
		// Bind this observation to the authenticated request route. Legacy
		// snapshots carry no proof and cannot authorize cross-account reuse.
		id := upstreamNewAPIResponseIdentity(a, target, base, false)
		data["wallet_route_identity"] = fmt.Sprintf("v2:%x", id)
	}
	return data, err
}

func upstreamNewAPIObservedTime(snapshot *UpstreamBalanceSnapshot, result upstreamBillingProbeHTTPResult, intervalMinutes int) {
	if !result.observedAt.IsZero() {
		snapshot.ReceivedAt = probeTimePtr(result.observedAt)
		snapshot.FreshUntil = probeTimePtr(result.observedAt.Add(2 * time.Duration(intervalMinutes) * time.Minute))
	}
}

func upstreamBalanceFailureStatus(result upstreamBillingProbeHTTPResult) string {
	switch result.statusCode {
	case http.StatusUnauthorized:
		return "invalid_key"
	case http.StatusForbidden:
		return "ip_forbidden"
	case http.StatusTooManyRequests:
		return "rate_limited"
	default:
		return upstreamBalanceReadReason(result)
	}
}

// Reject error envelopes before any billing numbers: New API deliberately
// reports these failures as HTTP 200, sometimes beside otherwise valid fields.
func upstreamBillingEnvelopeError(body []byte) error {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	if _, ok := envelope["error"]; ok {
		return fmt.Errorf("upstream billing error")
	}
	return nil
}
