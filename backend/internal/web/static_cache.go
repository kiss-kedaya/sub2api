//go:build embed || unit

package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// Vite emits content-hashed filenames under assets/, so the backend can apply
// immutable caching without relying on a reverse proxy to classify paths.
const staticAssetsCacheControl = "public, max-age=31536000, immutable"

// isFingerprintedEmbeddedAssetPath reports whether a cleaned URL path refers to
// a Vite asset whose filename contains the default eight-character build hash.
func isFingerprintedEmbeddedAssetPath(cleanPath string) bool {
	cleanPath = strings.TrimPrefix(cleanPath, "/")
	if !strings.HasPrefix(cleanPath, "assets/") {
		return false
	}

	filename := path.Base(cleanPath)
	extension := path.Ext(filename)
	stem := strings.TrimSuffix(filename, extension)
	const fingerprintLength = 8
	delimiterIndex := len(stem) - fingerprintLength - 1
	if extension == "" || delimiterIndex < 1 || stem[delimiterIndex] != '-' {
		return false
	}

	// Vite hashes use URL-safe characters and are stable for immutable caching.
	fingerprint := stem[delimiterIndex+1:]
	for _, char := range fingerprint {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '_' || char == '-' {
			continue
		}
		return false
	}
	return true
}

// isEmbeddedStaticAssetPath reports whether a cleaned URL path is a bundled
// frontend asset. Missing files under assets/ must 404 rather than fall back
// to index.html, otherwise browsers fail dynamic imports with
// "Failed to fetch dynamically imported module".
func isEmbeddedStaticAssetPath(cleanPath string) bool {
	cleanPath = strings.TrimPrefix(cleanPath, "/")
	return strings.HasPrefix(cleanPath, "assets/")
}

// applyStaticAssetCacheHeaders sets Cache-Control for long-cacheable static paths.
// index.html / SPA routes must keep no-cache and are not handled here.
func applyStaticAssetCacheHeaders(header http.Header, cleanPath string) {
	if header == nil || !isFingerprintedEmbeddedAssetPath(cleanPath) {
		return
	}
	header.Set("Cache-Control", staticAssetsCacheControl)
}

// isCompressibleStaticAsset reports whether an embedded static asset extension
// benefits from gzip transfer compression. Pre-compressed binary formats and
// dynamic HTML entrypoints are explicitly excluded.
func isCompressibleStaticAsset(cleanPath string) bool {
	switch strings.ToLower(path.Ext(cleanPath)) {
	case ".js", ".mjs", ".cjs", ".css", ".svg", ".json", ".txt", ".xml", ".wasm", ".map", ".webmanifest", ".csv":
		return true
	default:
		return false
	}
}

func isStaticHTMLPath(cleanPath string) bool {
	lower := strings.ToLower(strings.TrimPrefix(cleanPath, "/"))
	return lower == "" || lower == "index.html" || strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm")
}

// resolveStaticAssetContentType returns a deterministic MIME type for common
// web asset extensions (independent of host OS MIME registries) and falls back
// to mime.TypeByExtension + http.DetectContentType.
func resolveStaticAssetContentType(cleanPath string, raw []byte) string {
	switch strings.ToLower(path.Ext(cleanPath)) {
	case ".js", ".mjs", ".cjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json"
	case ".webmanifest":
		return "application/manifest+json"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".wasm":
		return "application/wasm"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	case ".woff":
		return "font/woff"
	}
	if ct := mime.TypeByExtension(path.Ext(cleanPath)); ct != "" {
		return ct
	}
	return http.DetectContentType(raw)
}

// acceptsGzipEncoding reports whether an Accept-Encoding header permits gzip
// with a non-zero quality weight (RFC 9110).
func acceptsGzipEncoding(header string) bool {
	if header == "" {
		return false
	}
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		segments := strings.Split(part, ";")
		coding := strings.ToLower(strings.TrimSpace(segments[0]))
		if coding != "gzip" && coding != "x-gzip" {
			continue
		}
		q := 1.0
		validQ := true
		for _, param := range segments[1:] {
			param = strings.TrimSpace(param)
			if len(param) < 2 {
				continue
			}
			if (param[0] == 'q' || param[0] == 'Q') && param[1] == '=' {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(param[2:]), 64)
				if err != nil {
					validQ = false
					break
				}
				q = parsed
			}
		}
		if validQ && q > 0 {
			return true
		}
	}
	return false
}

// ifNoneMatchMatches evaluates RFC 9110 weak comparison for If-None-Match
// against a quoted ETag.
func ifNoneMatchMatches(header, etag string) bool {
	if header == "" || etag == "" {
		return false
	}
	normTarget := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if candidate == "*" {
			return true
		}
		if strings.TrimPrefix(candidate, "W/") == normTarget {
			return true
		}
	}
	return false
}

func appendStaticVaryHeader(header http.Header, token string) {
	if header == nil || token == "" {
		return
	}
	existing := header.Values("Vary")
	for _, line := range existing {
		for _, part := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	if len(existing) == 0 {
		header.Set("Vary", token)
		return
	}
	joined := strings.TrimSpace(strings.Join(existing, ", "))
	if joined == "" {
		header.Set("Vary", token)
		return
	}
	header.Set("Vary", joined+", "+token)
}

type embeddedStaticAssetEntry struct {
	once        sync.Once
	err         error
	contentType string
	raw         []byte
	rawETag     string
	gzip        []byte
	gzipETag    string
}

// embeddedStaticAssetCache caches read bytes, content-hash ETags, and one-time
// gzip-compressed representations for immutable files inside an embedded dist FS.
type embeddedStaticAssetCache struct {
	fsys    fs.FS
	mu      sync.RWMutex
	entries map[string]*embeddedStaticAssetEntry
}

func newEmbeddedStaticAssetCache(fsys fs.FS) *embeddedStaticAssetCache {
	if fsys == nil {
		return nil
	}
	return &embeddedStaticAssetCache{
		fsys:    fsys,
		entries: make(map[string]*embeddedStaticAssetEntry),
	}
}

func (c *embeddedStaticAssetCache) getEntry(cleanPath string) *embeddedStaticAssetEntry {
	if c == nil || c.fsys == nil || cleanPath == "" {
		return nil
	}

	c.mu.RLock()
	entry, ok := c.entries[cleanPath]
	c.mu.RUnlock()
	if !ok {
		// Stat before inserting into the map so arbitrary 404 paths can never
		// allocate unbounded cache entries.
		info, err := fs.Stat(c.fsys, cleanPath)
		if err != nil || info.IsDir() {
			return nil
		}
		c.mu.Lock()
		if existing, exists := c.entries[cleanPath]; exists {
			entry = existing
		} else {
			entry = &embeddedStaticAssetEntry{}
			c.entries[cleanPath] = entry
		}
		c.mu.Unlock()
	}

	entry.once.Do(func() {
		f, err := c.fsys.Open(cleanPath)
		if err != nil {
			entry.err = err
			return
		}
		defer func() { _ = f.Close() }()

		raw, err := io.ReadAll(f)
		if err != nil {
			entry.err = err
			return
		}
		entry.raw = raw
		entry.contentType = resolveStaticAssetContentType(cleanPath, raw)

		digest := sha256.Sum256(raw)
		hashHex := hex.EncodeToString(digest[:16])
		entry.rawETag = `"` + hashHex + `"`

		if isCompressibleStaticAsset(cleanPath) && len(raw) > 0 {
			var buf bytes.Buffer
			gz, gzErr := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
			if gzErr == nil {
				if _, wErr := gz.Write(raw); wErr == nil {
					if cErr := gz.Close(); cErr == nil && buf.Len() > 0 && buf.Len() < len(raw) {
						entry.gzip = buf.Bytes()
						entry.gzipETag = `"` + hashHex + `-gzip"`
					}
				}
			}
		}
	})

	if entry.err != nil {
		return nil
	}
	return entry
}

// ServeHTTP serves an embedded static asset with encoding-aware ETag/304 and
// one-time in-memory gzip negotiation. Returns false when the request should
// fall back to http.FileServer (e.g. Range requests, non-GET/HEAD, or HTML).
func (c *embeddedStaticAssetCache) ServeHTTP(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	if c == nil || w == nil || r == nil {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.Header.Get("Range") != "" {
		return false
	}

	normalized := strings.TrimPrefix(path.Clean("/"+cleanPath), "/")
	if isStaticHTMLPath(normalized) {
		return false
	}

	entry := c.getEntry(normalized)
	if entry == nil {
		return false
	}

	header := w.Header()
	applyStaticAssetCacheHeaders(header, normalized)

	useGzip := len(entry.gzip) > 0 && acceptsGzipEncoding(r.Header.Get("Accept-Encoding"))
	if len(entry.gzip) > 0 {
		appendStaticVaryHeader(header, "Accept-Encoding")
	}

	etag := entry.rawETag
	body := entry.raw
	if useGzip {
		etag = entry.gzipETag
		body = entry.gzip
	}

	header.Set("ETag", etag)
	if ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}

	header.Set("Content-Type", entry.contentType)
	if useGzip {
		header.Set("Content-Encoding", "gzip")
	}
	header.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
	return true
}
