package service

import (
	"context"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// defaultModelAvailabilityDiagnosisCacheTTL bounds how stale a cached
	// "no available accounts" diagnosis may be. The diagnosis is read-only and
	// only chooses between 404 and 503, so a short TTL is safe: it keeps a
	// client retry storm from issuing one accounts-table query per request
	// (#5010) while a configuration fix becomes visible again within seconds.
	defaultModelAvailabilityDiagnosisCacheTTL = 5 * time.Second
	// modelAvailabilityDiagnosisCacheMaxEntries bounds memory even when
	// arbitrary, attacker-controlled model names reach the diagnosis path.
	modelAvailabilityDiagnosisCacheMaxEntries = 1024
	// modelAvailabilityDiagnosisCacheMaxKeyFieldLen caps cached key string length
	// so oversized client-supplied model names bypass caching (CWE-400).
	modelAvailabilityDiagnosisCacheMaxKeyFieldLen = 256
)

const (
	_ uint8 = iota
	diagnosisThinkingFalse
	diagnosisThinkingTrue
)

// modelAvailabilityDiagnosisCacheKey identifies one cached diagnosis with a
// pure value-type composite key (zero heap allocations on cache hits and immune
// to delimiter-injection collisions). Request-scoped fields remain empty/unset
// for context-independent diagnoses (OpenAI) and are populated from ctx for the
// generic (Anthropic/Gemini) support check.
type modelAvailabilityDiagnosisCacheKey struct {
	platform             string
	model                string
	groupID              int64
	noGroup              bool
	grouped              bool
	compositeRouteSource string
	requestedPublicModel string
	thinkingState        uint8
}

func newModelAvailabilityDiagnosisCacheKey(
	ctx context.Context,
	platform, model string,
	groupID *int64,
	grouped bool,
	withContext bool,
) modelAvailabilityDiagnosisCacheKey {
	key := modelAvailabilityDiagnosisCacheKey{
		platform: platform,
		model:    model,
		noGroup:  groupID == nil,
		grouped:  grouped,
	}
	if groupID != nil {
		key.groupID = *groupID
	}
	if withContext && ctx != nil {
		if source, ok := CompositeRouteSourceFromContext(ctx); ok {
			key.compositeRouteSource = source
		}
		if publicModel, ok := RequestedPublicModelFromContext(ctx); ok {
			key.requestedPublicModel = publicModel
		}
		if enabled, ok := ThinkingEnabledFromContext(ctx); ok {
			if enabled {
				key.thinkingState = diagnosisThinkingTrue
			} else {
				key.thinkingState = diagnosisThinkingFalse
			}
		}
	}
	return key
}

func (k modelAvailabilityDiagnosisCacheKey) singleflightKey() string {
	buf := make([]byte, 0, len(k.platform)+len(k.model)+len(k.compositeRouteSource)+len(k.requestedPublicModel)+48)
	buf = strconv.AppendQuote(buf, k.platform)
	buf = append(buf, '|')
	buf = strconv.AppendQuote(buf, k.model)
	buf = append(buf, '|')
	buf = strconv.AppendInt(buf, k.groupID, 10)
	buf = append(buf, '|')
	buf = strconv.AppendBool(buf, k.noGroup)
	buf = append(buf, '|')
	buf = strconv.AppendBool(buf, k.grouped)
	buf = append(buf, '|')
	buf = strconv.AppendQuote(buf, k.compositeRouteSource)
	buf = append(buf, '|')
	buf = strconv.AppendQuote(buf, k.requestedPublicModel)
	buf = append(buf, '|')
	buf = strconv.AppendUint(buf, uint64(k.thinkingState), 10)
	return string(buf)
}

type modelAvailabilityDiagnosisCacheEntry struct {
	diagnosis ModelAvailabilityDiagnosis
	expiresAt time.Time
}

// modelAvailabilityDiagnosisCache is an in-process, TTL-bounded cache with
// singleflight de-duplication for the "no available accounts" diagnosis.
// Concurrent misses for the same key share one database query instead of each
// issuing its own. The zero value is ready to use.
type modelAvailabilityDiagnosisCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[modelAvailabilityDiagnosisCacheKey]modelAvailabilityDiagnosisCacheEntry
	sf      singleflight.Group
}

// getOrLoad returns the cached diagnosis for key, loading it through load()
// on a miss. load reports whether its result is cacheable: lookup failures
// must stay uncached so the caller keeps the conservative 503 fallback and
// the next request retries the database.
func (c *modelAvailabilityDiagnosisCache) getOrLoad(
	key modelAvailabilityDiagnosisCacheKey,
	load func() (ModelAvailabilityDiagnosis, bool),
) ModelAvailabilityDiagnosis {
	if load == nil {
		return ModelAvailabilityDiagnosis{HasAccountsInPool: true, HasModelSupport: true}
	}
	if c == nil ||
		len(key.model) > modelAvailabilityDiagnosisCacheMaxKeyFieldLen ||
		len(key.requestedPublicModel) > modelAvailabilityDiagnosisCacheMaxKeyFieldLen ||
		len(key.compositeRouteSource) > modelAvailabilityDiagnosisCacheMaxKeyFieldLen {
		diagnosis, _ := load()
		return diagnosis
	}
	if diagnosis, ok := c.get(key, time.Now()); ok {
		return diagnosis
	}
	value, _, _ := c.sf.Do(key.singleflightKey(), func() (any, error) {
		now := time.Now()
		if diagnosis, ok := c.get(key, now); ok {
			return diagnosis, nil
		}
		diagnosis, cacheable := load()
		if cacheable {
			c.set(key, diagnosis, now)
		}
		return diagnosis, nil
	})
	if diagnosis, ok := value.(ModelAvailabilityDiagnosis); ok {
		return diagnosis
	}
	diagnosis, _ := load()
	return diagnosis
}

func (c *modelAvailabilityDiagnosisCache) get(key modelAvailabilityDiagnosisCacheKey, now time.Time) (ModelAvailabilityDiagnosis, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return ModelAvailabilityDiagnosis{}, false
	}
	if now.Before(entry.expiresAt) {
		return entry.diagnosis, true
	}
	c.mu.Lock()
	if cur, exists := c.entries[key]; exists && !now.Before(cur.expiresAt) {
		delete(c.entries, key)
	}
	c.mu.Unlock()
	return ModelAvailabilityDiagnosis{}, false
}

func (c *modelAvailabilityDiagnosisCache) set(key modelAvailabilityDiagnosisCacheKey, diagnosis ModelAvailabilityDiagnosis, now time.Time) {
	ttl := c.ttl
	if ttl <= 0 {
		ttl = defaultModelAvailabilityDiagnosisCacheTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[modelAvailabilityDiagnosisCacheKey]modelAvailabilityDiagnosisCacheEntry)
	}
	if len(c.entries) >= modelAvailabilityDiagnosisCacheMaxEntries {
		for cachedKey, entry := range c.entries {
			if !now.Before(entry.expiresAt) {
				delete(c.entries, cachedKey)
			}
		}
	}
	if len(c.entries) >= modelAvailabilityDiagnosisCacheMaxEntries {
		var oldestKey modelAvailabilityDiagnosisCacheKey
		var oldest time.Time
		found := false
		for cachedKey, entry := range c.entries {
			if !found || entry.expiresAt.Before(oldest) {
				oldestKey = cachedKey
				oldest = entry.expiresAt
				found = true
			}
		}
		if found {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = modelAvailabilityDiagnosisCacheEntry{diagnosis: diagnosis, expiresAt: now.Add(ttl)}
}
