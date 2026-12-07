//go:build embed || unit

package web

import "net/http"

// applyHTMLNoCacheHeaders marks settings-injected HTML as uncacheable at every
// layer (browser memory/disk cache, bfcache, and CDN edge caches) so stale
// tenant branding or per-request CSP nonces are never reused.
func applyHTMLNoCacheHeaders(header http.Header) {
	header.Set("Cache-Control", "no-cache, no-store, must-revalidate")
	header.Set("Pragma", "no-cache")
	header.Set("Expires", "0")
	header.Set("CDN-Cache-Control", "no-store")
	header.Set("Surrogate-Control", "no-store")
}
