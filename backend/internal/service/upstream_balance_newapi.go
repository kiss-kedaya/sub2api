package service

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	upstreamNewAPIMinInterval        = time.Minute + time.Second
	upstreamNewAPILocalDeferralDelay = 65 * time.Second
	upstreamNewAPIStatusFailureTTL   = 5 * time.Minute
	upstreamNewAPIStatusSuccessTTL   = 24 * time.Hour

	defaultNewAPIBalanceCacheMaxEntries = 4096
	defaultNewAPIBalanceCacheIdleTTL    = 30 * time.Minute
	defaultNewAPIStatusCacheMaxEntries  = 4096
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

type newAPIBalanceCacheItem struct {
	site         string
	read         *upstreamNewAPICachedRead
	refs         int
	lastUsed     time.Time
	nextDeadline time.Time
	elem         *list.Element
}

// boundedNewAPIBalanceCache bounds per-site New API balance read state with
// LRU + idle TTL eviction while never evicting entries that have an active
// in-flight read (refs > 0) or an unexpired per-site pacing deadline.
type boundedNewAPIBalanceCache struct {
	mu         sync.Mutex
	maxEntries int
	idleTTL    time.Duration
	order      *list.List
	items      map[string]*newAPIBalanceCacheItem
}

func (c *boundedNewAPIBalanceCache) initLocked() {
	if c.maxEntries <= 0 {
		c.maxEntries = defaultNewAPIBalanceCacheMaxEntries
	}
	if c.idleTTL <= 0 {
		c.idleTTL = defaultNewAPIBalanceCacheIdleTTL
	}
	if c.order == nil {
		c.order = list.New()
	}
	if c.items == nil {
		c.items = make(map[string]*newAPIBalanceCacheItem)
	}
}

func (c *boundedNewAPIBalanceCache) isEvictableLocked(item *newAPIBalanceCacheItem, now time.Time) bool {
	if item == nil || item.refs > 0 {
		return false
	}
	return item.nextDeadline.IsZero() || !now.Before(item.nextDeadline)
}

func (c *boundedNewAPIBalanceCache) removeLocked(item *newAPIBalanceCacheItem) {
	if item == nil {
		return
	}
	if item.elem != nil {
		c.order.Remove(item.elem)
		item.elem = nil
	}
	if cur, ok := c.items[item.site]; ok && cur == item {
		delete(c.items, item.site)
	}
}

func (c *boundedNewAPIBalanceCache) sweepExpiredLocked(now time.Time) int {
	if c.order == nil || now.IsZero() {
		return 0
	}
	removed := 0
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		item, ok := elem.Value.(*newAPIBalanceCacheItem)
		if !ok || item == nil {
			c.order.Remove(elem)
			elem = prev
			continue
		}
		if c.isEvictableLocked(item, now) && now.Sub(item.lastUsed) >= c.idleTTL {
			c.removeLocked(item)
			removed++
		}
		elem = prev
	}
	return removed
}

func (c *boundedNewAPIBalanceCache) evictOverflowLocked(now time.Time, targetLen int) int {
	if c.order == nil || len(c.items) <= targetLen {
		return 0
	}
	removed := 0
	// Pass 1: prefer evicting idle entries whose pacing deadline has already elapsed.
	for elem := c.order.Back(); elem != nil && len(c.items) > targetLen; {
		prev := elem.Prev()
		item, ok := elem.Value.(*newAPIBalanceCacheItem)
		if !ok || item == nil {
			c.order.Remove(elem)
			elem = prev
			continue
		}
		if c.isEvictableLocked(item, now) {
			c.removeLocked(item)
			removed++
		}
		elem = prev
	}
	// Pass 2: if still over the hard entry cap, evict the oldest non-in-flight
	// entries even if their pacing deadline is still in the future so rotating
	// hosts/proxies cannot grow the cache past maxEntries.
	for elem := c.order.Back(); elem != nil && len(c.items) > targetLen; {
		prev := elem.Prev()
		item, ok := elem.Value.(*newAPIBalanceCacheItem)
		if !ok || item == nil {
			c.order.Remove(elem)
			elem = prev
			continue
		}
		if item.refs == 0 {
			c.removeLocked(item)
			removed++
		}
		elem = prev
	}
	return removed
}

func (c *boundedNewAPIBalanceCache) checkout(site string, now time.Time) *newAPIBalanceCacheItem {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	if item, ok := c.items[site]; ok && item != nil {
		item.refs++
		item.lastUsed = now
		if item.elem != nil {
			c.order.MoveToFront(item.elem)
		}
		return item
	}

	c.sweepExpiredLocked(now)
	c.evictOverflowLocked(now, c.maxEntries-1)

	item := &newAPIBalanceCacheItem{
		site:     site,
		read:     &upstreamNewAPICachedRead{},
		refs:     1,
		lastUsed: now,
	}
	item.elem = c.order.PushFront(item)
	c.items[site] = item
	return item
}

func (c *boundedNewAPIBalanceCache) checkin(item *newAPIBalanceCacheItem, nextDeadline time.Time, now time.Time) {
	if item == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	if item.refs > 0 {
		item.refs--
	}
	item.lastUsed = now
	if nextDeadline.After(item.nextDeadline) {
		item.nextDeadline = nextDeadline
	}
	if cur, ok := c.items[item.site]; ok && cur == item && item.elem != nil {
		c.order.MoveToFront(item.elem)
	}
	c.evictOverflowLocked(now, c.maxEntries)
}

func (c *boundedNewAPIBalanceCache) SweepExpired(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.order == nil {
		return 0
	}
	c.initLocked()
	removed := c.sweepExpiredLocked(now)
	removed += c.evictOverflowLocked(now, c.maxEntries)
	return removed
}

func (c *boundedNewAPIBalanceCache) Load(site string) (*upstreamNewAPICachedRead, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if item, ok := c.items[site]; ok && item != nil {
		return item.read, true
	}
	return nil, false
}

func (c *boundedNewAPIBalanceCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

type newAPIStatusCacheItem struct {
	key   [32]byte
	entry upstreamNewAPIStatusCacheEntry
}

// boundedNewAPIStatusCache stores public /api/status responses in a bounded
// TTL + LRU cache and physically removes expired entries on read, write, and
// periodic sweep.
type boundedNewAPIStatusCache struct {
	mu         sync.Mutex
	maxEntries int
	order      *list.List
	items      map[[32]byte]*list.Element
}

func (c *boundedNewAPIStatusCache) initLocked() {
	if c.maxEntries <= 0 {
		c.maxEntries = defaultNewAPIStatusCacheMaxEntries
	}
	if c.order == nil {
		c.order = list.New()
	}
	if c.items == nil {
		c.items = make(map[[32]byte]*list.Element)
	}
}

func (c *boundedNewAPIStatusCache) removeElemLocked(elem *list.Element) {
	if elem == nil {
		return
	}
	c.order.Remove(elem)
	if item, ok := elem.Value.(*newAPIStatusCacheItem); ok && item != nil {
		delete(c.items, item.key)
	}
}

func (c *boundedNewAPIStatusCache) isExpired(entry upstreamNewAPIStatusCacheEntry, now time.Time) bool {
	return !now.IsZero() && !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt)
}

func (c *boundedNewAPIStatusCache) sweepExpiredLocked(now time.Time) int {
	if c.order == nil || now.IsZero() {
		return 0
	}
	removed := 0
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		item, ok := elem.Value.(*newAPIStatusCacheItem)
		if !ok || item == nil {
			c.order.Remove(elem)
			elem = prev
			continue
		}
		if c.isExpired(item.entry, now) {
			c.removeElemLocked(elem)
			removed++
		}
		elem = prev
	}
	return removed
}

func (c *boundedNewAPIStatusCache) LoadAt(key [32]byte, now time.Time) (upstreamBillingProbeHTTPResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return upstreamBillingProbeHTTPResult{}, false
	}
	elem, ok := c.items[key]
	if !ok {
		return upstreamBillingProbeHTTPResult{}, false
	}
	item, ok := elem.Value.(*newAPIStatusCacheItem)
	if !ok || item == nil {
		c.removeElemLocked(elem)
		return upstreamBillingProbeHTTPResult{}, false
	}
	if c.isExpired(item.entry, now) {
		c.removeElemLocked(elem)
		return upstreamBillingProbeHTTPResult{}, false
	}
	c.order.MoveToFront(elem)
	return item.entry.result, true
}

func (c *boundedNewAPIStatusCache) StoreAt(key [32]byte, entry upstreamNewAPIStatusCacheEntry, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()
	if entry.expiresAt.IsZero() && !now.IsZero() {
		entry.expiresAt = now.Add(upstreamNewAPIStatusSuccessTTL)
	}
	if elem, ok := c.items[key]; ok {
		if item, ok := elem.Value.(*newAPIStatusCacheItem); ok && item != nil {
			item.entry = entry
			c.order.MoveToFront(elem)
			return
		}
		c.removeElemLocked(elem)
	}
	c.sweepExpiredLocked(now)
	for len(c.items) >= c.maxEntries && c.order.Len() > 0 {
		c.removeElemLocked(c.order.Back())
	}
	elem := c.order.PushFront(&newAPIStatusCacheItem{key: key, entry: entry})
	c.items[key] = elem
}

func (c *boundedNewAPIStatusCache) SweepExpired(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.order == nil {
		return 0
	}
	return c.sweepExpiredLocked(now)
}

func (c *boundedNewAPIStatusCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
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
	} else if a != nil && a.SubsiteID != nil && *a.SubsiteID > 0 {
		// Tenant-bind authenticated New API balance cache entries and route proofs
		// for subsite accounts while preserving the legacy main-site hash shape
		// so rolling deploys keep matching existing main-site wallet_route_identity.
		identity["subsite"] = upstreamProbeSubsiteScope(a)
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
	headers.Del("X-Api-Key")
	headers.Del("Api-Key")
	headers.Del("X-Goog-Api-Key")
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

func parsePositiveUpstreamUserID(raw any) int64 {
	switch v := raw.(type) {
	case int64:
		if v > 0 {
			return v
		}
	case int:
		if v > 0 {
			return int64(v)
		}
	case float64:
		if v > 0 && v == float64(int64(v)) {
			return int64(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return n
		}
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// upstreamWalletGroupKey derives a non-sensitive wallet grouping fingerprint
// using only tenant scope, provider, canonical site, optional parsed upstream
// user ID, and the non-Authorization public route hash (no api_key/bearer).
// Keys with a proven upstream user ID carry the "u1:" prefix (exact); route-only
// keys carry "r1:" (partial) so overview aggregation can classify dedup fidelity.
func upstreamWalletGroupKey(a *Account, target upstreamBillingProbeTarget, base string, data map[string]any) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(base), "/")
	if a == nil && trimmedBase == "" {
		return ""
	}
	provider, site, userID := "", "", int64(0)
	if a != nil {
		provider, site, userID = accountOpsUpstreamIdentity(a)
	}
	if site == "" && trimmedBase != "" {
		site = canonicalAccountOpsSite(upstreamSiteRootURL(trimmedBase, "/"))
	}
	if site == "" {
		return ""
	}
	if userID <= 0 && data != nil {
		userID = parsePositiveUpstreamUserID(data[UpstreamBillingUserIDExtraKey])
	}
	routeID := upstreamNewAPIPublicWalletRoute(a, target, trimmedBase)
	subsite := upstreamProbeSubsiteScope(a)
	if userID > 0 {
		if data != nil {
			data[UpstreamBillingUserIDExtraKey] = userID
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("u1\x00%s\x00%s\x00%s\x00%d\x00%x", subsite, provider, site, userID, routeID)))
		return fmt.Sprintf("u1:%x", sum)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("r1\x00%s\x00%s\x00%s\x00%x", subsite, provider, site, routeID)))
	return fmt.Sprintf("r1:%x", sum)
}

func stampUpstreamWalletMetadata(a *Account, target upstreamBillingProbeTarget, base string, data map[string]any) {
	if data == nil {
		return
	}
	data["wallet_route_identity"] = upstreamWalletRouteProof(a, target, base)
	if groupKey := upstreamWalletGroupKey(a, target, base, data); groupKey != "" {
		data["wallet_group_key"] = groupKey
	}
}

func upstreamNewAPIBalanceCacheKey(a *Account, proxyURL string, base string) string {
	site := upstreamSiteRootURL(base, "/")
	var proxyID *int64
	if a != nil {
		proxyID = a.ProxyID
	}
	return upstreamProbeSubsiteScope(a) + "|" + upstreamProbeProxyHash(proxyURL, proxyID) + "|" + site
}

// fetchNewAPIBalance shares one IP budget per tenant+proxy+site. A local deferral
// carries no HTTP status, so unknown sites can still try their working billing protocol.
func (s *UpstreamBillingProbeService) fetchNewAPIBalance(ctx context.Context, a *Account, target upstreamBillingProbeTarget, base string) upstreamBillingProbeHTTPResult {
	cacheKey := upstreamNewAPIBalanceCacheKey(a, target.proxyURL, base)
	cacheItem := s.balanceCache.checkout(cacheKey, s.currentTime())
	cached := cacheItem.read
	defer func() {
		cached.mu.Lock()
		nextDeadline := cached.next
		cached.mu.Unlock()
		s.balanceCache.checkin(cacheItem, nextDeadline, s.currentTime())
	}()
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

		usageURL := upstreamSiteRootURL(base, upstreamNewAPIUsagePath)
		result := upstreamProbeFetchWithTransientRetry(ctx, s.currentTime, func() upstreamBillingProbeHTTPResult {
			return s.fetchUpstreamProbeBodyFollowingRedirects(ctx, a, target, usageURL, upstreamKindProbeMaxBodyBytes)
		})
		cached.mu.Lock()
		now = s.currentTime()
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
		return s.statusCache.LoadAt(id, s.currentTime())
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
		statusTimeout := upstreamBillingProbeRequestTimeout
		if upstreamBalanceRetryAllowed(ctx) {
			statusTimeout = upstreamBillingProbeSingleflightTimeout
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusTimeout)
		defer cancel()
		statusURL := upstreamSiteRootURL(base, upstreamNewAPIStatusPath)
		result := upstreamProbeFetchWithTransientRetry(fetchCtx, s.currentTime, func() upstreamBillingProbeHTTPResult {
			return s.fetchUpstreamProbeBody(fetchCtx, a, public, statusURL, upstreamKindProbeMaxBodyBytes)
		})
		now := s.currentTime()
		entry := upstreamNewAPIStatusCacheEntry{
			result:    result,
			expiresAt: now.Add(upstreamNewAPIStatusSuccessTTL),
		}
		if !upstreamNewAPIStatusHasEvidence(result) {
			entry.expiresAt = now.Add(upstreamNewAPIStatusFailureTTL)
		}
		s.statusCache.StoreAt(id, entry, now)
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
		// Bind this observation to the authenticated request route and also
		// record a non-sensitive wallet_group_key (plus upstream_billing_user_id
		// when known) so overview aggregation can deduplicate shared wallets.
		stampUpstreamWalletMetadata(a, target, base, data)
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
