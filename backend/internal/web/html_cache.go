//go:build embed

package web

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// defaultInjectedHTMLCacheTTL is the fallback lifetime of the rendered
// index.html. It bounds staleness when a cross-instance invalidation broadcast
// is lost: the next request after expiry re-reads settings from the database.
const defaultInjectedHTMLCacheTTL = 45 * time.Second

const (
	defaultHTMLCacheTenantKey = "main"
	maxHTMLCacheTenantEntries = 4096
)

type htmlCacheEntry struct {
	cachedHTML      []byte
	seoMeta         seoSiteMeta
	etag            string
	renderedVersion uint64
	expiresAt       time.Time
}

// HTMLCache manages the cached index.html with injected settings, partitioned by
// tenant key ("main" or "subsite:<id>") so subsite branding never leaks across hosts.
type HTMLCache struct {
	mu           sync.RWMutex
	entries      map[string]*htmlCacheEntry
	baseHTMLHash string // Hash of the original index.html (immutable after build)
	ttl          time.Duration
}

// CachedHTML represents the cache state
type CachedHTML struct {
	Content []byte
	SEOMeta seoSiteMeta
	ETag    string
}

// NewHTMLCache creates a new HTML cache instance with the default TTL
func NewHTMLCache() *HTMLCache {
	return NewHTMLCacheWithTTL(defaultInjectedHTMLCacheTTL)
}

// NewHTMLCacheWithTTL creates a cache whose rendered HTML expires after ttl.
// A non-positive ttl falls back to the default so a misconfiguration can never
// make the injection permanent again.
func NewHTMLCacheWithTTL(ttl time.Duration) *HTMLCache {
	if ttl <= 0 {
		ttl = defaultInjectedHTMLCacheTTL
	}
	return &HTMLCache{
		entries: make(map[string]*htmlCacheEntry, 4),
		ttl:     ttl,
	}
}

// SetBaseHTML initializes the cache with the base HTML template
func (c *HTMLCache) SetBaseHTML(baseHTML []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	hash := sha256.Sum256(baseHTML)
	c.baseHTMLHash = hex.EncodeToString(hash[:8]) // First 8 bytes for brevity
}

// Invalidate marks all cached tenant entries as stale.
func (c *HTMLCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.entries = make(map[string]*htmlCacheEntry, 4)
}

// InvalidateKey removes a single tenant entry from the cache.
func (c *HTMLCache) InvalidateKey(tenantKey string) {
	if tenantKey == "" {
		tenantKey = defaultHTMLCacheTenantKey
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, tenantKey)
}

// Get returns the cached main-site HTML or nil when absent/expired.
func (c *HTMLCache) Get() *CachedHTML {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.getLocked(defaultHTMLCacheTenantKey, 0, false)
}

// GetForVersion returns the cached main-site HTML only when it was rendered for
// the given settings version and has not outlived its TTL.
func (c *HTMLCache) GetForVersion(version uint64) *CachedHTML {
	return c.GetForKeyAndVersion(defaultHTMLCacheTenantKey, version)
}

// GetForKeyAndVersion returns the cached HTML for tenantKey only when it was
// rendered for the given settings version and has not outlived its TTL.
func (c *HTMLCache) GetForKeyAndVersion(tenantKey string, version uint64) *CachedHTML {
	if tenantKey == "" {
		tenantKey = defaultHTMLCacheTenantKey
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.getLocked(tenantKey, version, true)
}

func (c *HTMLCache) getLocked(tenantKey string, version uint64, checkVersion bool) *CachedHTML {
	if c.entries == nil {
		return nil
	}
	entry, ok := c.entries[tenantKey]
	if !ok || entry == nil || entry.cachedHTML == nil {
		return nil
	}
	if !entry.expiresAt.IsZero() && !time.Now().Before(entry.expiresAt) {
		return nil
	}
	if checkVersion && entry.renderedVersion != version {
		return nil
	}
	return &CachedHTML{
		Content: entry.cachedHTML,
		SEOMeta: entry.seoMeta,
		ETag:    entry.etag,
	}
}

// ETag returns the ETag of the currently cached main-site HTML, if any.
func (c *HTMLCache) ETag() string {
	return c.ETagForKey(defaultHTMLCacheTenantKey)
}

// ETagForKey returns the ETag of the cached HTML for tenantKey, if any.
func (c *HTMLCache) ETagForKey(tenantKey string) string {
	if tenantKey == "" {
		tenantKey = defaultHTMLCacheTenantKey
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.entries == nil {
		return ""
	}
	entry := c.entries[tenantKey]
	if entry == nil || entry.cachedHTML == nil {
		return ""
	}
	return entry.etag
}

// Set updates the main-site cache entry with version 0.
func (c *HTMLCache) Set(html []byte, settingsJSON []byte) {
	c.SetForVersion(html, settingsJSON, 0)
}

// SetForVersion stores rendered main-site HTML together with its settings version.
func (c *HTMLCache) SetForVersion(html []byte, settingsJSON []byte, version uint64) {
	c.SetForKeyAndVersion(defaultHTMLCacheTenantKey, html, settingsJSON, version)
}

// SetForKeyAndVersion stores rendered HTML for tenantKey with settings version and
// restarts its TTL window. Returns the generated ETag.
func (c *HTMLCache) SetForKeyAndVersion(tenantKey string, html []byte, settingsJSON []byte, version uint64) string {
	if tenantKey == "" {
		tenantKey = defaultHTMLCacheTenantKey
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.entries == nil {
		c.entries = make(map[string]*htmlCacheEntry, 4)
	}
	if _, exists := c.entries[tenantKey]; !exists && len(c.entries) >= maxHTMLCacheTenantEntries {
		now := time.Now()
		for k, v := range c.entries {
			if k != defaultHTMLCacheTenantKey && (v == nil || !now.Before(v.expiresAt)) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= maxHTMLCacheTenantEntries {
			for k := range c.entries {
				if k != defaultHTMLCacheTenantKey {
					delete(c.entries, k)
					break
				}
			}
		}
	}

	etag := c.generateETag(tenantKey, settingsJSON)
	c.entries[tenantKey] = &htmlCacheEntry{
		cachedHTML:      html,
		seoMeta:         extractSEOSiteMeta(settingsJSON),
		renderedVersion: version,
		etag:            etag,
		expiresAt:       time.Now().Add(c.ttl),
	}
	return etag
}

// generateETag creates an ETag from base HTML hash + tenant key + settings hash.
func (c *HTMLCache) generateETag(tenantKey string, settingsJSON []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(tenantKey))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(settingsJSON)
	sum := h.Sum(nil)
	return `"` + c.baseHTMLHash + "-" + hex.EncodeToString(sum[:8]) + `"`
}
