package service

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// defaultUpstreamBalanceSharedCacheMaxEntries bounds in-memory dedup caches
	// so rotating subsite URLs or API keys cannot grow heap unboundedly.
	defaultUpstreamBalanceSharedCacheMaxEntries = 4096
	// defaultUpstreamBalanceSharedCacheMaxTTL matches the maximum configurable
	// balance probe interval so stale entries expire automatically.
	defaultUpstreamBalanceSharedCacheMaxTTL = time.Duration(upstreamBillingProbeMaxIntervalMinutes) * time.Minute
	// defaultUpstreamSiteGateMaxEntries caps retained idle per-host gates.
	defaultUpstreamSiteGateMaxEntries = 4096
	// defaultUpstreamSiteGateIdleTTL evicts idle per-host gates after inactivity.
	defaultUpstreamSiteGateIdleTTL = 30 * time.Minute
)

type boundedSharedBalanceItem struct {
	key       string
	entry     upstreamBalanceSharedEntry
	expiresAt time.Time
}

// boundedSharedBalanceCache is a concurrency-safe, zero-value-ready LRU+TTL
// cache for upstream balance dedup observations.
type boundedSharedBalanceCache struct {
	mu         sync.Mutex
	maxEntries int
	maxTTL     time.Duration
	order      *list.List // front = MRU, back = LRU
	items      map[string]*list.Element
}

func (c *boundedSharedBalanceCache) initLocked() {
	if c.maxEntries <= 0 {
		c.maxEntries = defaultUpstreamBalanceSharedCacheMaxEntries
	}
	if c.maxTTL <= 0 {
		c.maxTTL = defaultUpstreamBalanceSharedCacheMaxTTL
	}
	if c.order == nil {
		c.order = list.New()
	}
	if c.items == nil {
		c.items = make(map[string]*list.Element)
	}
}

func (c *boundedSharedBalanceCache) removeElementLocked(elem *list.Element) {
	if elem == nil {
		return
	}
	if item, ok := elem.Value.(*boundedSharedBalanceItem); ok && item != nil {
		delete(c.items, item.key)
	}
	c.order.Remove(elem)
}

func (c *boundedSharedBalanceCache) sweepExpiredLocked(now time.Time) int {
	if c.order == nil || now.IsZero() {
		return 0
	}
	removed := 0
	for elem := c.order.Back(); elem != nil; {
		prev := elem.Prev()
		item, ok := elem.Value.(*boundedSharedBalanceItem)
		if !ok || item == nil {
			c.order.Remove(elem)
			elem = prev
			continue
		}
		if !item.expiresAt.IsZero() && !now.Before(item.expiresAt) {
			c.removeElementLocked(elem)
			removed++
		}
		elem = prev
	}
	return removed
}

func (c *boundedSharedBalanceCache) StoreAt(key string, entry upstreamBalanceSharedEntry, now time.Time) {
	if key == "" {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.initLocked()

	expiresAt := now.Add(c.maxTTL)
	if elem, ok := c.items[key]; ok {
		if item, ok := elem.Value.(*boundedSharedBalanceItem); ok && item != nil {
			item.entry = entry
			item.expiresAt = expiresAt
			c.order.MoveToFront(elem)
			return
		}
		c.removeElementLocked(elem)
	}

	if len(c.items) >= c.maxEntries {
		c.sweepExpiredLocked(now)
	}
	for len(c.items) >= c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.removeElementLocked(back)
	}

	item := &boundedSharedBalanceItem{
		key:       key,
		entry:     entry,
		expiresAt: expiresAt,
	}
	c.items[key] = c.order.PushFront(item)
}

func (c *boundedSharedBalanceCache) LoadAt(key string, now time.Time) (upstreamBalanceSharedEntry, bool) {
	if key == "" {
		return upstreamBalanceSharedEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return upstreamBalanceSharedEntry{}, false
	}
	elem, ok := c.items[key]
	if !ok {
		return upstreamBalanceSharedEntry{}, false
	}
	item, ok := elem.Value.(*boundedSharedBalanceItem)
	if !ok || item == nil {
		c.removeElementLocked(elem)
		return upstreamBalanceSharedEntry{}, false
	}
	if !now.IsZero() && !item.expiresAt.IsZero() && !now.Before(item.expiresAt) {
		c.removeElementLocked(elem)
		return upstreamBalanceSharedEntry{}, false
	}
	c.order.MoveToFront(elem)
	return item.entry, true
}

// Load reads an entry without applying a wall-clock cutoff; runtime paths use
// LoadAt with the service clock so fake-clock tests stay deterministic.
func (c *boundedSharedBalanceCache) Load(key string) (upstreamBalanceSharedEntry, bool) {
	return c.LoadAt(key, time.Time{})
}

func (c *boundedSharedBalanceCache) Delete(key string) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		return
	}
	if elem, ok := c.items[key]; ok {
		c.removeElementLocked(elem)
	}
}

func (c *boundedSharedBalanceCache) DeleteByDonorAccountID(accountID int64) int {
	if accountID <= 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.order == nil {
		return 0
	}
	removed := 0
	for elem := c.order.Front(); elem != nil; {
		next := elem.Next()
		item, ok := elem.Value.(*boundedSharedBalanceItem)
		if !ok || item == nil {
			c.order.Remove(elem)
			elem = next
			continue
		}
		if item.entry.donorAccountID == accountID {
			c.removeElementLocked(elem)
			removed++
		}
		elem = next
	}
	return removed
}

func (c *boundedSharedBalanceCache) SweepExpired(now time.Time) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sweepExpiredLocked(now)
}

func (c *boundedSharedBalanceCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

type siteGateEntry struct {
	key      string
	ch       chan struct{}
	refs     int
	lastUsed time.Time
	lruElem  *list.Element // non-nil only while refs == 0
}

// boundedSiteGatePool provides per-site serialization gates with reference
// counting and bounded LRU+TTL reclamation of idle gates. Active gates
// (refs > 0) are never evicted so per-site mutual exclusion is preserved.
type boundedSiteGatePool struct {
	mu         sync.Mutex
	maxEntries int
	idleTTL    time.Duration
	gates      map[string]*siteGateEntry
	idleLRU    *list.List // front = MRU idle, back = LRU idle
}

func (p *boundedSiteGatePool) initLocked() {
	if p.maxEntries <= 0 {
		p.maxEntries = defaultUpstreamSiteGateMaxEntries
	}
	if p.idleTTL <= 0 {
		p.idleTTL = defaultUpstreamSiteGateIdleTTL
	}
	if p.gates == nil {
		p.gates = make(map[string]*siteGateEntry)
	}
	if p.idleLRU == nil {
		p.idleLRU = list.New()
	}
}

func (p *boundedSiteGatePool) evictIdleElemLocked(elem *list.Element) {
	if elem == nil {
		return
	}
	p.idleLRU.Remove(elem)
	entry, ok := elem.Value.(*siteGateEntry)
	if !ok || entry == nil {
		return
	}
	entry.lruElem = nil
	if entry.refs == 0 {
		delete(p.gates, entry.key)
	}
}

func (p *boundedSiteGatePool) sweepExpiredIdleLocked(now time.Time) int {
	if p.idleLRU == nil || now.IsZero() || p.idleTTL <= 0 {
		return 0
	}
	removed := 0
	for elem := p.idleLRU.Back(); elem != nil; {
		prev := elem.Prev()
		entry, ok := elem.Value.(*siteGateEntry)
		if !ok || entry == nil {
			p.idleLRU.Remove(elem)
			elem = prev
			continue
		}
		if !entry.lastUsed.IsZero() && !now.Before(entry.lastUsed.Add(p.idleTTL)) {
			p.evictIdleElemLocked(elem)
			removed++
		} else {
			// idleLRU is ordered most-recently-used at Front, oldest at Back.
			break
		}
		elem = prev
	}
	return removed
}

func (p *boundedSiteGatePool) checkout(siteKey string, now time.Time) *siteGateEntry {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	if existing, ok := p.gates[siteKey]; ok {
		existing.refs++
		existing.lastUsed = now
		if existing.lruElem != nil {
			p.idleLRU.Remove(existing.lruElem)
			existing.lruElem = nil
		}
		return existing
	}

	p.sweepExpiredIdleLocked(now)
	for len(p.gates) >= p.maxEntries && p.idleLRU.Len() > 0 {
		p.evictIdleElemLocked(p.idleLRU.Back())
	}

	created := &siteGateEntry{
		key:      siteKey,
		ch:       make(chan struct{}, 1),
		refs:     1,
		lastUsed: now,
	}
	p.gates[siteKey] = created
	return created
}

func (p *boundedSiteGatePool) checkin(entry *siteGateEntry, now time.Time) {
	if entry == nil {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry.refs > 0 {
		entry.refs--
	}
	entry.lastUsed = now
	if entry.refs > 0 {
		return
	}
	// If we grew above maxEntries during an active burst, reclaim immediately.
	if len(p.gates) > p.maxEntries {
		delete(p.gates, entry.key)
		return
	}
	entry.lruElem = p.idleLRU.PushFront(entry)
	p.sweepExpiredIdleLocked(now)
}

func (p *boundedSiteGatePool) SweepIdle(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sweepExpiredIdleLocked(now)
}

func (p *boundedSiteGatePool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.gates)
}

type accountInvalidationEntry struct {
	accountID int64
	seq       uint64
}

// boundedAccountInvalidationTracker records per-account cache invalidation
// generations under a hard entry bound so in-flight probes that started before
// an account update or deletion cannot repopulate shared balance caches.
type boundedAccountInvalidationTracker struct {
	mu               sync.Mutex
	maxEntries       int
	nextSeq          uint64
	evictedWatermark uint64
	order            *list.List // front = MRU, back = LRU
	items            map[int64]*list.Element
}

func (t *boundedAccountInvalidationTracker) initLocked() {
	if t.maxEntries <= 0 {
		t.maxEntries = defaultUpstreamBalanceSharedCacheMaxEntries
	}
	if t.order == nil {
		t.order = list.New()
	}
	if t.items == nil {
		t.items = make(map[int64]*list.Element)
	}
}

func (t *boundedAccountInvalidationTracker) SnapshotSeq() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.nextSeq
}

func (t *boundedAccountInvalidationTracker) Record(accountID int64) uint64 {
	if accountID <= 0 {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.initLocked()
	t.nextSeq++
	seq := t.nextSeq
	if elem, ok := t.items[accountID]; ok {
		if entry, ok := elem.Value.(*accountInvalidationEntry); ok && entry != nil {
			entry.seq = seq
			t.order.MoveToFront(elem)
			return seq
		}
		t.order.Remove(elem)
		delete(t.items, accountID)
	}
	for len(t.items) >= t.maxEntries {
		back := t.order.Back()
		if back == nil {
			break
		}
		t.order.Remove(back)
		if evicted, ok := back.Value.(*accountInvalidationEntry); ok && evicted != nil {
			delete(t.items, evicted.accountID)
			if evicted.seq > t.evictedWatermark {
				t.evictedWatermark = evicted.seq
			}
		}
	}
	t.items[accountID] = t.order.PushFront(&accountInvalidationEntry{
		accountID: accountID,
		seq:       seq,
	})
	return seq
}

func (t *boundedAccountInvalidationTracker) InvalidatedSince(accountID int64, startSeq uint64) bool {
	if accountID <= 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.items != nil {
		if elem, ok := t.items[accountID]; ok {
			if entry, ok := elem.Value.(*accountInvalidationEntry); ok && entry != nil {
				return entry.seq > startSeq
			}
		}
	}
	return t.evictedWatermark > startSeq
}

// upstreamSameHostProbeStaggerDelay inserts a brief cancellable pause between
// consecutive network probes targeting the same upstream host in scheduled
// runs so multiple keys on one relay do not fire back-to-back bursts.
// Kept as a var so unit tests can shrink it.
var upstreamSameHostProbeStaggerDelay = 500 * time.Millisecond

// upstreamBillingProbeScheduledHostConcurrency bounds how many scheduled probes
// in RunDue may target the same normalized upstream hostname simultaneously.
// Default 1 serializes accounts aimed at the same host across subsites/proxies
// during scheduled sweeps so upstream WAFs/rate-limiters are not tripped by
// batch bursts, while distinct hosts proceed concurrently.
// Kept as a var so unit tests can exercise both serialized (1) and bounded (>1)
// per-host throttling.
var upstreamBillingProbeScheduledHostConcurrency = 1

type hostThrottleEntry struct {
	host        string
	cap         int
	sem         chan struct{}
	refs        int
	lastUsed    time.Time
	lastNetDone time.Time
	lruElem     *list.Element // non-nil only while refs == 0
}

// boundedHostThrottlePool enforces a bounded per-normalized-host semaphore and
// optional post-network stagger pacing for scheduled batch sweeps, reclaiming
// idle entries by LRU + TTL while never evicting active entries (refs > 0).
type boundedHostThrottlePool struct {
	mu         sync.Mutex
	maxEntries int
	idleTTL    time.Duration
	entries    map[string]*hostThrottleEntry
	idleLRU    *list.List // front = MRU idle, back = LRU idle
}

func (p *boundedHostThrottlePool) initLocked() {
	if p.maxEntries <= 0 {
		p.maxEntries = defaultUpstreamSiteGateMaxEntries
	}
	if p.idleTTL <= 0 {
		p.idleTTL = defaultUpstreamSiteGateIdleTTL
	}
	if p.entries == nil {
		p.entries = make(map[string]*hostThrottleEntry)
	}
	if p.idleLRU == nil {
		p.idleLRU = list.New()
	}
}

func (p *boundedHostThrottlePool) evictIdleElemLocked(elem *list.Element) {
	if elem == nil {
		return
	}
	p.idleLRU.Remove(elem)
	entry, ok := elem.Value.(*hostThrottleEntry)
	if !ok || entry == nil {
		return
	}
	entry.lruElem = nil
	if entry.refs == 0 {
		delete(p.entries, entry.host)
	}
}

func (p *boundedHostThrottlePool) sweepExpiredIdleLocked(now time.Time) int {
	if p.idleLRU == nil || now.IsZero() || p.idleTTL <= 0 {
		return 0
	}
	removed := 0
	for elem := p.idleLRU.Back(); elem != nil; {
		prev := elem.Prev()
		entry, ok := elem.Value.(*hostThrottleEntry)
		if !ok || entry == nil {
			p.idleLRU.Remove(elem)
			elem = prev
			continue
		}
		if !entry.lastUsed.IsZero() && !now.Before(entry.lastUsed.Add(p.idleTTL)) {
			p.evictIdleElemLocked(elem)
			removed++
		} else {
			break
		}
		elem = prev
	}
	return removed
}

func (p *boundedHostThrottlePool) checkout(host string, limit int, now time.Time) *hostThrottleEntry {
	if limit < 1 {
		limit = 1
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initLocked()

	if existing, ok := p.entries[host]; ok {
		if existing.refs == 0 && existing.cap != limit {
			existing.cap = limit
			existing.sem = make(chan struct{}, limit)
		}
		existing.refs++
		existing.lastUsed = now
		if existing.lruElem != nil {
			p.idleLRU.Remove(existing.lruElem)
			existing.lruElem = nil
		}
		return existing
	}

	p.sweepExpiredIdleLocked(now)
	for len(p.entries) >= p.maxEntries && p.idleLRU.Len() > 0 {
		p.evictIdleElemLocked(p.idleLRU.Back())
	}

	created := &hostThrottleEntry{
		host:     host,
		cap:      limit,
		sem:      make(chan struct{}, limit),
		refs:     1,
		lastUsed: now,
	}
	p.entries[host] = created
	return created
}

func (p *boundedHostThrottlePool) checkin(entry *hostThrottleEntry, now time.Time) {
	if entry == nil {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry.refs > 0 {
		entry.refs--
	}
	entry.lastUsed = now
	if entry.refs > 0 {
		return
	}
	if len(p.entries) > p.maxEntries {
		delete(p.entries, entry.host)
		return
	}
	entry.lruElem = p.idleLRU.PushFront(entry)
	p.sweepExpiredIdleLocked(now)
}

func (p *boundedHostThrottlePool) lastNetworkDone(entry *hostThrottleEntry) time.Time {
	if entry == nil {
		return time.Time{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return entry.lastNetDone
}

func (p *boundedHostThrottlePool) recordNetworkDone(entry *hostThrottleEntry, doneAt time.Time) {
	if entry == nil || doneAt.IsZero() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if doneAt.After(entry.lastNetDone) {
		entry.lastNetDone = doneAt
	}
}

func (p *boundedHostThrottlePool) SweepIdle(now time.Time) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sweepExpiredIdleLocked(now)
}

func (p *boundedHostThrottlePool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

type upstreamProbeBatchContextKey struct{}
type upstreamProbeNetworkCounterKey struct{}

// withUpstreamProbeBatchDedup tags a manual batch probe run with an opaque
// identifier so peers sharing a proven wallet or exact API key within the same
// batch reuse the live balance read performed earlier in that batch.
func withUpstreamProbeBatchDedup(ctx context.Context, batchID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, upstreamProbeBatchContextKey{}, batchID)
}

func upstreamProbeBatchID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(upstreamProbeBatchContextKey{}).(string)
	return id
}

func withUpstreamProbeNetworkCounter(ctx context.Context) (context.Context, *atomic.Int32) {
	if ctx == nil {
		ctx = context.Background()
	}
	counter := &atomic.Int32{}
	return context.WithValue(ctx, upstreamProbeNetworkCounterKey{}, counter), counter
}

func recordUpstreamProbeNetworkCall(ctx context.Context) {
	if ctx == nil {
		return
	}
	if counter, ok := ctx.Value(upstreamProbeNetworkCounterKey{}).(*atomic.Int32); ok && counter != nil {
		counter.Add(1)
	}
}

type upstreamBalanceSharedEntry struct {
	donorAccountID int64
	observedAt     time.Time
	upstreamKind   string
	source         string
	httpStatus     int
	batchID        string
	data           map[string]any
}

func upstreamProbeResolvedBaseURL(account *Account) string {
	if account == nil {
		return ""
	}
	baseURL := account.GetCredential("base_url")
	if account.IsCNProvider() && account.IsAdaptiveAPIProtocol() {
		baseURL = account.GetCNProtocolBaseURL(APIProtocolChatCompletions)
	}
	if account.Platform == PlatformOpenAI && strings.TrimSpace(baseURL) == "" {
		return "https://api.openai.com"
	}
	return strings.TrimSpace(baseURL)
}

// upstreamProbeProxyHash returns a tenant-safe proxy route discriminator so
// accounts targeting the same host through different proxies stay isolated in
// siteGates and New API balanceCache buckets.
func upstreamProbeProxyHash(proxyURL string, proxyID *int64) string {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed != "" {
		sum := sha256.Sum256([]byte(trimmed))
		return "proxy:" + hex.EncodeToString(sum[:8])
	}
	if proxyID != nil && *proxyID > 0 {
		return "proxy_id:" + strconv.FormatInt(*proxyID, 10)
	}
	return "direct"
}

// upstreamProbeNormalizedHost returns the normalized upstream hostname
// (lowercased, trailing DNS dot stripped, independent of scheme, port, path,
// subsite, or proxy) used for per-host concurrency throttling and pacing in
// scheduled batch sweeps.
func upstreamProbeNormalizedHost(account *Account) string {
	if account == nil {
		return ""
	}
	trimmed := strings.TrimSpace(upstreamProbeResolvedBaseURL(account))
	if trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil {
			host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
			if host != "" {
				return host
			}
		}
	}
	if account.ID > 0 {
		return fmt.Sprintf("account:%d", account.ID)
	}
	return ""
}

// upstreamProbeSiteKey returns a tenant- and proxy-isolated canonical site key
// (subsite|proxy_scope|scheme://host[:port]) used to serialize and stagger
// probes aimed at the same upstream host without cross-tenant interference.
func upstreamProbeSiteKey(account *Account) string {
	if account == nil {
		return ""
	}
	site := upstreamProbeSiteKeyFromURL(upstreamProbeResolvedBaseURL(account), account.ID)
	if site == "" {
		return ""
	}
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	return upstreamProbeSubsiteScope(account) + "|" + upstreamProbeProxyHash(proxyURL, account.ProxyID) + "|" + site
}

func upstreamProbeSiteKeyFromURL(rawBaseURL string, fallbackAccountID int64) string {
	trimmed := strings.TrimSpace(rawBaseURL)
	if trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Hostname() != "" {
			scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
			if scheme == "" {
				scheme = "https"
			}
			host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
			port := parsed.Port()
			if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
				port = ""
			}
			authority := host
			if port != "" {
				authority = net.JoinHostPort(host, port)
			} else if strings.Contains(host, ":") {
				authority = "[" + host + "]"
			}
			if authority != "" {
				return scheme + "://" + authority
			}
		}
	}
	if fallbackAccountID > 0 {
		return fmt.Sprintf("account:%d", fallbackAccountID)
	}
	return ""
}

func upstreamProbeSubsiteScope(account *Account) string {
	if account == nil || account.SubsiteID == nil {
		return "main"
	}
	return "subsite:" + strconv.FormatInt(*account.SubsiteID, 10)
}

// upstreamWalletRouteProof computes the authenticated per-account route proof
// stored inside snapshot.Balance.Data["wallet_route_identity"]. Using the
// trimmed base URL keeps probe writes aligned with opsBalanceWalletIdentity.
func upstreamWalletRouteProof(account *Account, target upstreamBillingProbeTarget, baseURL string) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	id := upstreamNewAPIResponseIdentity(account, target, trimmedBase, false)
	return fmt.Sprintf("v2:%x", id)
}

// canonicalExactBalanceRoute normalizes the resolved Sub2API balance endpoint
// URL (preserving non-root versioned path prefixes such as /tenant/v2 vs
// /tenant/v2/v1) so exact-key balance reuse only shares observations between
// accounts that hit the exact same upstream route.
func canonicalExactBalanceRoute(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	endpoint := buildOpenAIEndpointURL(trimmed, upstreamBalanceProbePath)
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		if (u.Scheme == "https" && n == 443) || (u.Scheme == "http" && n == 80) {
			port = ""
		}
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/")
}

// upstreamExactKeyBalanceCacheKey uniquely identifies one upstream balance
// request credential & resolved route (subsite, resolved endpoint route, API
// key, effective headers, and proxy URL) independent of local platform label.
// Two accounts using the exact same API key on the same effective route (e.g.
// https://relay.example and https://relay.example/v1) safely share one balance
// read, while distinct path routes (/tenant/v2 vs /tenant/v2/v1) stay isolated.
func upstreamExactKeyBalanceCacheKey(account *Account, target upstreamBillingProbeTarget, baseURL string) string {
	if account == nil || target.apiKey == "" {
		return ""
	}
	route := canonicalExactBalanceRoute(baseURL)
	if route == "" {
		return ""
	}
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	headers.Set("Authorization", "Bearer "+target.apiKey)
	account.ApplyHeaderOverrides(context.Background(), headers)
	identity := map[string]any{
		"subsite":           upstreamProbeSubsiteScope(account),
		"route":             route,
		"api_key":           target.apiKey,
		"effective_headers": headers,
		"effective_proxy":   target.proxyURL,
	}
	raw, _ := json.Marshal(identity)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// upstreamSharedWalletCacheKey returns a tenant-scoped shared wallet cache key
// only when account already carries an authenticated wallet_route_identity
// proof matching its current credentials, headers, proxy, and base URL.
func upstreamSharedWalletCacheKey(account *Account) string {
	walletID := opsBalanceWalletIdentity(account)
	if walletID == "" {
		return ""
	}
	return upstreamProbeSubsiteScope(account) + ":" + walletID
}

func (s *UpstreamBillingProbeService) acquireSiteGate(ctx context.Context, siteKey string) (func(), bool, bool) {
	if s == nil || siteKey == "" {
		return func() {}, false, true
	}
	entry := s.siteGates.checkout(siteKey, s.currentTime())
	releaseRef := func(held bool) {
		if held {
			<-entry.ch
		}
		s.siteGates.checkin(entry, s.currentTime())
	}
	select {
	case entry.ch <- struct{}{}:
		return sync.OnceFunc(func() { releaseRef(true) }), false, true
	default:
	}
	select {
	case entry.ch <- struct{}{}:
		return sync.OnceFunc(func() { releaseRef(true) }), true, true
	case <-ctx.Done():
		releaseRef(false)
		return nil, true, false
	}
}

func (s *UpstreamBillingProbeService) acquireHostThrottle(
	ctx context.Context,
	hostKey string,
	maxPerHost int,
	stagger time.Duration,
) (func(madeNetworkCall bool), bool) {
	if s == nil || hostKey == "" {
		return func(bool) {}, true
	}
	entry := s.hostThrottles.checkout(hostKey, maxPerHost, s.currentTime())
	releaseRef := func(held bool, madeNetworkCall bool) {
		if madeNetworkCall {
			s.hostThrottles.recordNetworkDone(entry, time.Now())
		}
		if held {
			<-entry.sem
		}
		s.hostThrottles.checkin(entry, s.currentTime())
	}
	select {
	case entry.sem <- struct{}{}:
	case <-ctx.Done():
		releaseRef(false, false)
		return nil, false
	}
	if stagger > 0 {
		if lastDone := s.hostThrottles.lastNetworkDone(entry); !lastDone.IsZero() {
			if wait := stagger - time.Since(lastDone); wait > 0 {
				if !upstreamBalanceWait(ctx, wait) {
					releaseRef(true, false)
					return nil, false
				}
			}
		}
	}
	var once sync.Once
	return func(madeNetworkCall bool) {
		once.Do(func() {
			releaseRef(true, madeNetworkCall)
		})
	}, true
}

// sweepDedupCaches reclaims expired entries from the bounded balance dedup
// caches, idle per-site serialization gates, per-host throttles, and New API
// balance/status caches.
func (s *UpstreamBillingProbeService) sweepDedupCaches(now time.Time) {
	if s == nil {
		return
	}
	s.sameKeyBalanceCache.SweepExpired(now)
	s.sharedWalletCache.SweepExpired(now)
	s.siteGates.SweepIdle(now)
	s.hostThrottles.SweepIdle(now)
	s.balanceCache.SweepExpired(now)
	s.statusCache.SweepExpired(now)
}

// InvalidateAccountCache records a new invalidation generation for accountID,
// evicts any cached balance dedup observations donated by accountID, and
// sweeps expired entries across dedup caches and site gates.
// Callers invoke this on account updates or deletions so rotated URLs/keys do
// not linger in memory and in-flight probes cannot repopulate stale entries.
func (s *UpstreamBillingProbeService) InvalidateAccountCache(accountID int64) {
	if s == nil {
		return
	}
	s.accountInvalidations.Record(accountID)
	s.sameKeyBalanceCache.DeleteByDonorAccountID(accountID)
	s.sharedWalletCache.DeleteByDonorAccountID(accountID)
	s.sweepDedupCaches(s.currentTime())
}

// publishSharedBalanceIfCurrent publishes a live balance observation only when
// the donor account has not been invalidated since probeStartSeq. Re-checking
// after storing closes the race where InvalidateAccountCache executes
// concurrently with publication.
func (s *UpstreamBillingProbeService) publishSharedBalanceIfCurrent(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
	snapshot *UpstreamBillingProbeSnapshot,
	probeStartSeq uint64,
) {
	if s == nil || account == nil {
		return
	}
	if s.accountInvalidations.InvalidatedSince(account.ID, probeStartSeq) {
		return
	}
	s.recordSharedBalanceObservation(ctx, account, target, baseURL, snapshot)
	if s.accountInvalidations.InvalidatedSince(account.ID, probeStartSeq) {
		s.sameKeyBalanceCache.DeleteByDonorAccountID(account.ID)
		s.sharedWalletCache.DeleteByDonorAccountID(account.ID)
	}
}

func cloneBalanceValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			out[k] = cloneBalanceValue(val)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for i, item := range typed {
			if cloned, ok := cloneBalanceValue(item).(map[string]any); ok {
				out[i] = cloned
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneBalanceValue(item)
		}
		return out
	default:
		return v
	}
}

func cloneBalanceData(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	out, _ := cloneBalanceValue(src).(map[string]any)
	return out
}

func (s *UpstreamBillingProbeService) recordSharedBalanceObservation(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
	snapshot *UpstreamBillingProbeSnapshot,
) {
	if s == nil || account == nil || snapshot == nil || snapshot.Balance == nil {
		return
	}
	bal := snapshot.Balance
	if bal.Status != UpstreamBillingProbeStatusOK || bal.Data == nil || bal.ReceivedAt == nil || bal.ReceivedAt.IsZero() {
		return
	}
	// Custom usage extractors are configured per account with arbitrary endpoints
	// and extraction rules; never publish them into shared credential/wallet caches.
	if bal.Source == UpstreamBalanceSourceCustomUsage || opsConfiguredCustomUsage(account) {
		return
	}
	entry := upstreamBalanceSharedEntry{
		donorAccountID: account.ID,
		observedAt:     bal.ReceivedAt.UTC(),
		upstreamKind:   normalizeUpstreamKind(snapshot.UpstreamKind),
		source:         bal.Source,
		httpStatus:     bal.HTTPStatus,
		batchID:        upstreamProbeBatchID(ctx),
		data:           cloneBalanceData(bal.Data),
	}

	now := s.currentTime()
	if exactKey := upstreamExactKeyBalanceCacheKey(account, target, baseURL); exactKey != "" {
		s.sameKeyBalanceCache.StoreAt(exactKey, entry, now)
	}

	// Only share wallet-level observations across different API keys when the
	// donor actually carries a finite wallet_balance and has a proven wallet
	// identity on this authenticated route.
	if _, hasWallet := opsNumber(bal.Data["wallet_balance"]); !hasWallet {
		return
	}
	// Evaluate wallet identity against the newly written snapshot so a freshly
	// proven donor immediately publishes to its shared wallet cache entry.
	donorAccount := *account
	donorAccount.Extra = make(map[string]any, len(account.Extra)+1)
	for k, v := range account.Extra {
		donorAccount.Extra[k] = v
	}
	donorAccount.Extra[UpstreamBillingProbeExtraKey] = snapshot
	if walletKey := upstreamSharedWalletCacheKey(&donorAccount); walletKey != "" {
		s.sharedWalletCache.StoreAt(walletKey, entry, now)
	}
}

func (s *UpstreamBillingProbeService) evictSharedBalanceOnAuthFailure(
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
) {
	if s == nil || account == nil {
		return
	}
	if exactKey := upstreamExactKeyBalanceCacheKey(account, target, baseURL); exactKey != "" {
		s.sameKeyBalanceCache.Delete(exactKey)
	}
}

func upstreamSharedEntryReusable(ctx context.Context, entry upstreamBalanceSharedEntry, balanceIntervalMinutes int, now time.Time) bool {
	if entry.observedAt.IsZero() || entry.observedAt.After(now) {
		return false
	}
	if batchID := upstreamProbeBatchID(ctx); batchID != "" {
		return entry.batchID == batchID && now.Sub(entry.observedAt) < time.Duration(balanceIntervalMinutes)*time.Minute
	}
	if !upstreamProbeIsAutomated(ctx) {
		return false
	}
	ttl := time.Duration(balanceIntervalMinutes) * time.Minute
	if ttl < upstreamBillingProbeMinIntervalMinutes*time.Minute {
		ttl = upstreamBillingProbeMinIntervalMinutes * time.Minute
	}
	return now.Sub(entry.observedAt) < ttl
}

// tryReuseSharedBalance attempts to satisfy a balance read from a fresh
// observation captured by either:
//  1. An account with the exact same API key, site, headers, proxy, and subsite.
//  2. A sibling account that shares the exact same proven wallet identity
//     (provider + site + user_id + public route + subsite, where BOTH donor and
//     consumer hold valid wallet_route_identity proofs).
//
// In case (2), ONLY shared wallet-level fields (wallet_balance, wallet_used,
// wallet_status, unit metadata) are updated; per-key fields (quota_used,
// quota_limit, key-scoped remaining, unlimited, plan_name, expires_at, windows,
// and this account's own wallet_route_identity) are strictly preserved.
func (s *UpstreamBillingProbeService) tryReuseSharedBalance(
	ctx context.Context,
	account *Account,
	target upstreamBillingProbeTarget,
	baseURL string,
	balanceIntervalMinutes int,
	now time.Time,
	previous *UpstreamBillingProbeSnapshot,
	snapshot *UpstreamBillingProbeSnapshot,
) bool {
	if s == nil || account == nil || snapshot == nil {
		return false
	}
	if !upstreamProbeIsAutomated(ctx) && upstreamProbeBatchID(ctx) == "" {
		return false
	}
	// Accounts with an active custom usage extractor have account-specific
	// endpoints/extractors and must never bypass them via shared probe caches.
	if opsConfiguredCustomUsage(account) {
		return false
	}
	// Never mask a previous auth/IP rejection (401/403) with a cached peer
	// reading: a rejected account must prove recovery directly against the
	// upstream once its backoff elapses.
	if previous != nil && previous.Balance != nil &&
		(previous.Balance.LastError == "invalid_key" || previous.Balance.LastError == "ip_forbidden") {
		return false
	}

	// 1. Exact same API key + resolved route + subsite: full balance payload is identical,
	// unless the current probe already proved a conflicting upstream kind (e.g. relay
	// migrated from New API to Sub2API and /v1/sub2api/billing just succeeded).
	provedKind := ""
	if snapshot.Status == UpstreamBillingProbeStatusOK {
		provedKind = normalizeUpstreamKind(snapshot.UpstreamKind)
	}
	if exactKey := upstreamExactKeyBalanceCacheKey(account, target, baseURL); exactKey != "" {
		if entry, ok := s.sameKeyBalanceCache.LoadAt(exactKey, now); ok &&
			entry.donorAccountID != account.ID &&
			entry.source != UpstreamBalanceSourceCustomUsage &&
			(provedKind == "" || entry.upstreamKind == "" || entry.upstreamKind == provedKind) &&
			upstreamSharedEntryReusable(ctx, entry, balanceIntervalMinutes, now) {
			cloned := cloneBalanceData(entry.data)
			// Stamp THIS account's own route proof and non-sensitive wallet group metadata.
			stampUpstreamWalletMetadata(account, target, baseURL, cloned)
			applyUpstreamBalanceScope(cloned)
			if provedKind == "" && entry.upstreamKind != "" {
				snapshot.UpstreamKind = entry.upstreamKind
			}
			nextAt := entry.observedAt.Add(nextProbeDelay(balanceIntervalMinutes, 0))
			if !nextAt.After(now) {
				nextAt = now.Add(nextProbeDelay(balanceIntervalMinutes, 0))
			}
			snapshot.Balance = &UpstreamBalanceSnapshot{
				Status:        UpstreamBillingProbeStatusOK,
				Data:          cloned,
				ReceivedAt:    probeTimePtr(entry.observedAt),
				FreshUntil:    probeTimePtr(entry.observedAt.Add(2 * time.Duration(balanceIntervalMinutes) * time.Minute)),
				LastAttemptAt: now,
				NextProbeAt:   probeTimePtr(nextAt),
				HTTPStatus:    entry.httpStatus,
				Source:        entry.source,
			}
			return true
		}
	}

	// 2. Different API key on the same proven shared wallet: consumer must
	// already hold its own valid wallet_route_identity proof and prior OK
	// balance snapshot (never masking an invalid_key/ip_forbidden rejection)
	// so per-key fields are never fabricated or mixed.
	if previous == nil || previous.Balance == nil || previous.Balance.Data == nil || previous.Balance.ReceivedAt == nil {
		return false
	}
	if previous.Balance.Status != UpstreamBillingProbeStatusOK && previous.Balance.Status != UpstreamBillingProbeStatusPending {
		return false
	}
	if previous.Balance.LastError == "invalid_key" || previous.Balance.LastError == "ip_forbidden" {
		return false
	}
	if previous.Balance.Source == UpstreamBalanceSourceCustomUsage {
		return false
	}
	walletKey := upstreamSharedWalletCacheKey(account)
	if walletKey == "" {
		return false
	}
	entry, ok := s.sharedWalletCache.LoadAt(walletKey, now)
	if !ok ||
		entry.donorAccountID == account.ID ||
		entry.source == UpstreamBalanceSourceCustomUsage ||
		!upstreamSharedEntryReusable(ctx, entry, balanceIntervalMinutes, now) {
		return false
	}
	effectiveKind := normalizeUpstreamKind(snapshot.UpstreamKind)
	if effectiveKind == "" {
		effectiveKind = normalizeUpstreamKind(previous.UpstreamKind)
	}
	if effectiveKind != "" && entry.upstreamKind != "" && effectiveKind != entry.upstreamKind {
		return false
	}
	if effectiveKind == "" {
		effectiveKind = entry.upstreamKind
	}
	// Only skip live probing via shared-wallet reuse when this key is purely
	// backed by the shared wallet (no independent per-key quota cap/remaining/
	// subscription windows). Keys with per-key limits must run their own live
	// probe so stale per-key balances are never stamped with fresh timestamps.
	if !canReuseSharedWalletWithoutLiveProbe(effectiveKind, previous.Balance.Data) {
		return false
	}
	donorWalletBalance, hasWallet := opsNumber(entry.data["wallet_balance"])
	if !hasWallet {
		return false
	}

	// Start strictly from THIS account's own previous balance data so per-key
	// metadata (plan_name, expires_at, wallet_route_identity) stays isolated.
	merged := cloneBalanceData(previous.Balance.Data)
	merged["wallet_balance"] = donorWalletBalance
	merged["wallet_status"] = "available"
	if donorWalletUsed, ok := opsNumber(entry.data["wallet_used"]); ok {
		merged["wallet_used"] = donorWalletUsed
	} else {
		delete(merged, "wallet_used")
	}
	for _, field := range []string{"wallet_unit", "unit", "unit_assumed", "quota_per_unit"} {
		if val, exists := entry.data[field]; exists {
			merged[field] = cloneBalanceValue(val)
		}
	}
	// On Sub2API unrestricted wallet-mode keys (no per-key quota_limit or
	// windows), `remaining` mirrors the shared user wallet balance.
	if effectiveKind == UpstreamKindSub2API && isSub2APIWalletModeBalanceData(merged) {
		merged["remaining"] = donorWalletBalance
	}
	// Re-assert THIS account's own authenticated route proof and non-sensitive wallet group metadata.
	stampUpstreamWalletMetadata(account, target, baseURL, merged)
	applyUpstreamBalanceScope(merged)

	if entry.upstreamKind != "" && snapshot.UpstreamKind == "" {
		snapshot.UpstreamKind = entry.upstreamKind
	}
	source := previous.Balance.Source
	if source == "" {
		source = entry.source
	}
	nextAt := entry.observedAt.Add(nextProbeDelay(balanceIntervalMinutes, 0))
	if !nextAt.After(now) {
		nextAt = now.Add(nextProbeDelay(balanceIntervalMinutes, 0))
	}
	snapshot.Balance = &UpstreamBalanceSnapshot{
		Status:        UpstreamBillingProbeStatusOK,
		Data:          merged,
		ReceivedAt:    probeTimePtr(entry.observedAt),
		FreshUntil:    probeTimePtr(entry.observedAt.Add(2 * time.Duration(balanceIntervalMinutes) * time.Minute)),
		LastAttemptAt: now,
		NextProbeAt:   probeTimePtr(nextAt),
		HTTPStatus:    entry.httpStatus,
		Source:        source,
	}
	return true
}

func isSub2APIWalletModeBalanceData(data map[string]any) bool {
	if data == nil {
		return false
	}
	if mode, _ := data["mode"].(string); mode == "quota_limited" {
		return false
	}
	if _, hasQuotaLimit := data["quota_limit"]; hasQuotaLimit {
		return false
	}
	if _, hasWindows := data["windows"]; hasWindows {
		return false
	}
	if unlimited, _ := data["unlimited"].(bool); unlimited {
		return false
	}
	return true
}

// canReuseSharedWalletWithoutLiveProbe reports whether an account's spendable
// balance depends solely on the shared wallet rather than independent per-key
// quotas or windows, making it safe to reuse a sibling's wallet observation and
// advance ReceivedAt/FreshUntil/NextProbeAt without masking stale per-key stats.
func canReuseSharedWalletWithoutLiveProbe(upstreamKind string, data map[string]any) bool {
	if data == nil {
		return false
	}
	if mode, _ := data["mode"].(string); mode == "quota_limited" {
		return false
	}
	if _, hasQuotaLimit := data["quota_limit"]; hasQuotaLimit {
		return false
	}
	if _, hasWindows := data["windows"]; hasWindows {
		return false
	}
	if unlimited, _ := data["unlimited"].(bool); unlimited {
		// On Sub2API, unlimited=true comes from a subscription (-1 remaining),
		// not a shared wallet. On New API, unlimited_quota=true has no per-key
		// remaining cap and is bounded solely by the shared user wallet.
		if upstreamKind == UpstreamKindSub2API {
			return false
		}
		if _, hasRemaining := data["remaining"]; hasRemaining {
			return false
		}
		return true
	}
	if upstreamKind == UpstreamKindSub2API {
		if _, hasQuotaUsed := data["quota_used"]; hasQuotaUsed {
			return false
		}
		return isSub2APIWalletModeBalanceData(data)
	}
	if _, hasRemaining := data["remaining"]; hasRemaining {
		return false
	}
	if _, hasQuotaUsed := data["quota_used"]; hasQuotaUsed {
		return false
	}
	_, hasWallet := opsNumber(data["wallet_balance"])
	return hasWallet
}
