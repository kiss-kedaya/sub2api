// Package ipquality classifies client IPs by their hosting/proxy nature.
package ipquality

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

var lookupURL = "http://ip-api.com/batch?fields=status,query,hosting,proxy,country,regionName,city,isp&lang=zh-CN"

type cacheEntry struct {
	datacenter bool
	geo        Geo
	failed     bool
	expiresAt  time.Time
	elem       *list.Element
}

type inflightLookup struct {
	done chan struct{}
}

// Geo is the human-readable location ip-api reports for an address. Fields stay
// empty when the provider has no data, so callers can render "unknown" instead
// of failing the whole request.
type Geo struct {
	Country string `json:"country"`
	Region  string `json:"region"`
	City    string `json:"city"`
	ISP     string `json:"isp"`
	// Hosting marks datacenter/cloud ranges. It is also true for proxy
	// endpoints so a VPN/datacenter egress is never presented as a home line.
	Hosting bool `json:"hosting"`
}

var (
	mu              sync.Mutex
	cache           = map[string]cacheEntry{}
	cacheLRU        = list.New()
	inflight        = map[string]*inflightLookup{}
	ttl             = 24 * time.Hour
	negativeTTL     = 5 * time.Minute
	maxCacheEntries = 65536
	httpClient      = &http.Client{Timeout: 8 * time.Second}
)

type batchResult struct {
	Status     string `json:"status"`
	Query      string `json:"query"`
	Hosting    bool   `json:"hosting"`
	Proxy      bool   `json:"proxy"`
	Country    string `json:"country"`
	RegionName string `json:"regionName"`
	City       string `json:"city"`
	ISP        string `json:"isp"`
}

// ClassifyDatacenterIPs returns the subset of ips that ip-api flags as
// hosting or proxy. Lookups are best-effort: on transport/API failure cached
// answers are used and unknown IPs are treated as residential, so a third
// party outage never locks users out.
func ClassifyDatacenterIPs(ctx context.Context, ips []string) map[string]bool {
	out := map[string]bool{}
	for ip, entry := range resolveIPs(ctx, ips) {
		if entry.datacenter {
			out[ip] = true
		}
	}
	return out
}

// LookupGeo resolves country/region/city/ISP (plus the hosting flag) for ips. It
// shares the batch endpoint and the cache of ClassifyDatacenterIPs, so a page
// that shows both the datacenter warning and the location costs one ip-api
// round trip. Lookups are best-effort: unresolved addresses are simply absent
// from the map and third-party failures never surface as errors.
func LookupGeo(ctx context.Context, ips []string) map[string]Geo {
	out := map[string]Geo{}
	for ip, entry := range resolveIPs(ctx, ips) {
		out[ip] = entry.geo
	}
	return out
}

type waitingIP struct {
	ip   string
	call *inflightLookup
}

func normalizeIPKey(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil || addr.Zone() != "" {
		return "", false
	}
	return addr.Unmap().String(), true
}

// resolveIPs fulfills ips from the bounded LRU cache and coalesces concurrent
// misses per IP (singleflight across both single-IP and overlapping batch calls)
// while keeping upstream requests batched up to 100 IPs per round trip.
func resolveIPs(ctx context.Context, ips []string) map[string]cacheEntry {
	unique := make([]string, 0, len(ips))
	origByCanon := make(map[string][]string, len(ips))
	seenOrig := make(map[string]struct{}, len(ips))
	for _, raw := range ips {
		trimmed := strings.TrimSpace(raw)
		canon, ok := normalizeIPKey(trimmed)
		if !ok {
			continue
		}
		if _, exists := origByCanon[canon]; !exists {
			unique = append(unique, canon)
		}
		if _, dup := seenOrig[trimmed]; !dup {
			seenOrig[trimmed] = struct{}{}
			origByCanon[canon] = append(origByCanon[canon], trimmed)
		}
	}
	if len(unique) == 0 {
		return nil
	}

	canonOut := make(map[string]cacheEntry, len(unique))
	pending := unique
	for attempt := 0; attempt < 2 && len(pending) > 0; attempt++ {
		now := time.Now()
		var toFetch []string
		var waiting []waitingIP
		var myCall *inflightLookup

		mu.Lock()
		for _, ip := range pending {
			if entry, ok := cache[ip]; ok {
				if now.Before(entry.expiresAt) {
					touchCacheEntryLocked(ip, entry)
					if !entry.failed {
						canonOut[ip] = entry
					}
					continue
				}
				deleteCacheEntryLocked(ip, entry)
			}
			if ctx.Err() != nil {
				continue
			}
			if call, ok := inflight[ip]; ok {
				waiting = append(waiting, waitingIP{ip: ip, call: call})
				continue
			}
			toFetch = append(toFetch, ip)
		}
		if len(toFetch) > 0 {
			myCall = &inflightLookup{done: make(chan struct{})}
			for _, ip := range toFetch {
				inflight[ip] = myCall
			}
		}
		endpoint := lookupURL
		client := httpClient
		mu.Unlock()

		// Always complete and publish our own claimed batch BEFORE waiting on any
		// peer call so two overlapping batches can never form a wait cycle.
		if len(toFetch) > 0 {
			fetchAndCacheBatch(ctx, toFetch, myCall, endpoint, client, canonOut)
		}
		if len(waiting) == 0 {
			break
		}

		seenCalls := make(map[*inflightLookup]struct{}, len(waiting))
		canceled := false
		for _, w := range waiting {
			if _, ok := seenCalls[w.call]; ok {
				continue
			}
			seenCalls[w.call] = struct{}{}
			select {
			case <-w.call.done:
			case <-ctx.Done():
				canceled = true
			}
			if canceled {
				break
			}
		}

		var nextPending []string
		now = time.Now()
		mu.Lock()
		for _, w := range waiting {
			if entry, ok := cache[w.ip]; ok && now.Before(entry.expiresAt) {
				touchCacheEntryLocked(w.ip, entry)
				if !entry.failed {
					canonOut[w.ip] = entry
				}
				continue
			}
			if !canceled && ctx.Err() == nil {
				nextPending = append(nextPending, w.ip)
			}
		}
		mu.Unlock()
		pending = nextPending
	}

	out := make(map[string]cacheEntry, len(seenOrig))
	for canon, entry := range canonOut {
		for _, orig := range origByCanon[canon] {
			out[orig] = entry
		}
	}
	return out
}

func fetchAndCacheBatch(
	ctx context.Context,
	toFetch []string,
	call *inflightLookup,
	endpoint string,
	client *http.Client,
	out map[string]cacheEntry,
) {
	defer func() {
		mu.Lock()
		for _, ip := range toFetch {
			if inflight[ip] == call {
				delete(inflight, ip)
			}
		}
		mu.Unlock()
		close(call.done)
	}()

	for start := 0; start < len(toFetch); start += 100 {
		end := min(start+100, len(toFetch))
		chunk := toFetch[start:end]
		results, err := lookupWith(ctx, endpoint, client, chunk)
		now := time.Now()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var netErr net.Error
			abortBatch := errors.Is(err, errLookupStatus) ||
				errors.Is(err, context.DeadlineExceeded) ||
				(errors.As(err, &netErr) && netErr.Timeout())
			target := chunk
			if abortBatch {
				target = toFetch[start:]
			}
			mu.Lock()
			for _, ip := range target {
				putCacheLocked(ip, cacheEntry{
					failed:    true,
					expiresAt: now.Add(negativeTTL),
				})
			}
			mu.Unlock()
			if abortBatch {
				break
			}
			continue
		}
		chunkSet := make(map[string]struct{}, len(chunk))
		for _, ip := range chunk {
			chunkSet[ip] = struct{}{}
		}
		resolved := make(map[string]struct{}, len(results))
		mu.Lock()
		for _, result := range results {
			q, ok := normalizeIPKey(result.Query)
			if !ok {
				continue
			}
			if _, inChunk := chunkSet[q]; !inChunk {
				continue
			}
			resolved[q] = struct{}{}
			if result.Status != "success" {
				putCacheLocked(q, cacheEntry{
					failed:    true,
					expiresAt: now.Add(negativeTTL),
				})
				continue
			}
			entry := cacheEntry{
				datacenter: result.Hosting || result.Proxy,
				geo:        geoOf(result),
				expiresAt:  now.Add(ttl),
			}
			putCacheLocked(q, entry)
			out[q] = entry
		}
		for _, ip := range chunk {
			if _, ok := resolved[ip]; !ok {
				putCacheLocked(ip, cacheEntry{
					failed:    true,
					expiresAt: now.Add(negativeTTL),
				})
			}
		}
		mu.Unlock()
	}
}

func touchCacheEntryLocked(ip string, entry cacheEntry) {
	if cacheLRU == nil {
		cacheLRU = list.New()
	}
	if entry.elem != nil {
		cacheLRU.MoveToFront(entry.elem)
		return
	}
	entry.elem = cacheLRU.PushFront(ip)
	cache[ip] = entry
}

func deleteCacheEntryLocked(ip string, entry cacheEntry) {
	delete(cache, ip)
	if entry.elem != nil && cacheLRU != nil {
		cacheLRU.Remove(entry.elem)
	}
}

func putCacheLocked(ip string, entry cacheEntry) {
	if maxCacheEntries <= 0 {
		return
	}
	if cache == nil {
		cache = make(map[string]cacheEntry)
	}
	if cacheLRU == nil {
		cacheLRU = list.New()
	}
	if existing, ok := cache[ip]; ok {
		if existing.elem != nil {
			cacheLRU.MoveToFront(existing.elem)
			entry.elem = existing.elem
		} else {
			entry.elem = cacheLRU.PushFront(ip)
		}
		cache[ip] = entry
		return
	}
	evictIfFullLocked()
	entry.elem = cacheLRU.PushFront(ip)
	cache[ip] = entry
}

func evictIfFullLocked() {
	for len(cache) >= maxCacheEntries && cacheLRU.Len() > 0 {
		back := cacheLRU.Back()
		key, _ := back.Value.(string)
		cacheLRU.Remove(back)
		if cur, ok := cache[key]; ok && cur.elem == back {
			delete(cache, key)
		}
	}
	if len(cache) < maxCacheEntries {
		return
	}
	// Fallback if entries were placed directly into cache without cacheLRU.
	now := time.Now()
	for k, e := range cache {
		if !now.Before(e.expiresAt) {
			delete(cache, k)
		}
	}
	for k := range cache {
		if len(cache) < maxCacheEntries {
			break
		}
		delete(cache, k)
	}
}

// geoFieldMaxRunes bounds provider-controlled strings before they reach an HTTP
// response and the UI. ip-api is a third party; a broken or hostile answer must
// not be able to bloat the payload or wreck the layout.
const geoFieldMaxRunes = 64

func geoOf(result batchResult) Geo {
	return Geo{
		Country: clampGeoField(result.Country),
		Region:  clampGeoField(result.RegionName),
		City:    clampGeoField(result.City),
		ISP:     clampGeoField(result.ISP),
		Hosting: result.Hosting || result.Proxy,
	}
}

func clampGeoField(value string) string {
	trimmed := strings.TrimSpace(value)
	runes := []rune(trimmed)
	if len(runes) <= geoFieldMaxRunes {
		return trimmed
	}
	return string(runes[:geoFieldMaxRunes])
}

func lookupWith(ctx context.Context, endpoint string, client *http.Client, ips []string) ([]batchResult, error) {
	payload, err := json.Marshal(ips)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errLookupStatus
	}
	const maxLookupResponseBytes = 1 << 20
	var results []batchResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxLookupResponseBytes)).Decode(&results); err != nil {
		return nil, err
	}
	return results, nil
}

type lookupStatusError struct{}

func (lookupStatusError) Error() string { return "ip-api lookup failed" }

var errLookupStatus = lookupStatusError{}
