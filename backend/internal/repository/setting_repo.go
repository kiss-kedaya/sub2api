package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/Wei-Shaw/sub2api/ent/setting"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/singleflight"
)

// settingCacheTTL controls the process-local settings cache. Settings change
// infrequently (usually from the admin UI); successful writes invalidate the
// affected entries immediately. The TTL is a safety net for writes performed
// by another process/instance, so cross-instance changes become visible within
// a bounded interval.
const settingCacheTTL = 30 * time.Second
const settingQueryTimeout = 30 * time.Second
const settingKeyCacheMaxEntries = 4096
const settingPruneMaxBatch = 1000

type settingCacheEntry struct {
	setting   *service.Setting // nil when found is false (negative cache)
	found     bool
	expiresAt int64 // unix nanoseconds
}

type settingAllCacheEntry struct {
	values    map[string]string
	expiresAt int64 // unix nanoseconds
}

type settingRepository struct {
	client *ent.Client

	mu         sync.RWMutex
	keyCache   map[string]settingCacheEntry
	allCache   *settingAllCacheEntry
	version    atomic.Uint64
	keyVersion atomic.Uint64
	loadSingle singleflight.Group
}

var (
	_ service.AtomicSettingRepository     = (*settingRepository)(nil)
	_ service.SettingCacheInvalidator     = (*settingRepository)(nil)
	_ service.SettingCacheVersionProvider = (*settingRepository)(nil)
	_ service.SettingPrefixPruner         = (*settingRepository)(nil)
)

func NewSettingRepository(client *ent.Client) service.SettingRepository {
	return &settingRepository{
		client:   client,
		keyCache: make(map[string]settingCacheEntry),
	}
}

// CacheVersion returns a monotonically increasing mutation counter incremented on
// every local write or cache invalidation. Downstream public snapshot caches use
// this lock-free token to invalidate immediately without polling the DB.
func (r *settingRepository) CacheVersion() uint64 {
	if r == nil {
		return 0
	}
	return r.version.Load()
}

func (r *settingRepository) peekKeyCache(key string) (settingCacheEntry, bool) {
	nowNano := time.Now().UnixNano()
	r.mu.RLock()
	entry, ok := r.keyCache[key]
	r.mu.RUnlock()
	if !ok || nowNano >= entry.expiresAt {
		return settingCacheEntry{}, false
	}
	return entry, true
}

// storeKeyCacheIfVersion avoids a stale in-flight read repopulating an entry
// after a successful write invalidated it.
func (r *settingRepository) storeKeyCacheIfVersion(key string, entry settingCacheEntry, version uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keyVersion.Load() != version {
		return
	}
	if r.keyCache == nil {
		r.keyCache = make(map[string]settingCacheEntry)
	}
	if len(r.keyCache) >= settingKeyCacheMaxEntries {
		r.pruneKeyCacheLocked(time.Now().UnixNano())
	}
	r.keyCache[key] = entry
}

func (r *settingRepository) storeMultipleKeyCacheIfVersion(entries map[string]settingCacheEntry, version uint64) {
	if len(entries) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keyVersion.Load() != version {
		return
	}
	if r.keyCache == nil {
		r.keyCache = make(map[string]settingCacheEntry, len(entries))
	}
	if len(r.keyCache)+len(entries) >= settingKeyCacheMaxEntries {
		r.pruneKeyCacheLocked(time.Now().UnixNano())
	}
	for key, entry := range entries {
		r.keyCache[key] = entry
	}
}

// pruneKeyCacheLocked evicts expired entries first, then high-cardinality
// non-config runtime entries if the cache is still at capacity, so hot system
// configuration keys remain resident without unbounded map growth.
func (r *settingRepository) pruneKeyCacheLocked(nowNano int64) {
	for k, v := range r.keyCache {
		if nowNano >= v.expiresAt {
			delete(r.keyCache, k)
		}
	}
	if len(r.keyCache) < settingKeyCacheMaxEntries {
		return
	}
	for k := range r.keyCache {
		if service.IsNonConfigSettingKey(k) {
			delete(r.keyCache, k)
		}
	}
}

func (r *settingRepository) storeAllCacheIfVersion(entry *settingAllCacheEntry, version uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.version.Load() != version {
		return
	}
	r.allCache = entry
}

func (r *settingRepository) cacheVersion() uint64 {
	return r.version.Load()
}

func (r *settingRepository) keyCacheVersion() uint64 {
	return r.keyVersion.Load()
}

func (r *settingRepository) invalidateKeyCache(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keyVersion.Add(1)
	delete(r.keyCache, key)
	if !service.IsNonConfigSettingKey(key) {
		r.version.Add(1)
		r.allCache = nil
	}
}

// InvalidateKeys invalidates the cached entries for the specified keys.
// High-cardinality runtime ledger keys (excluded from GetAll) only clear their
// per-key cache entry without thrashing the GetAll cache or public snapshot version.
func (r *settingRepository) InvalidateKeys(keys ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keyVersion.Add(1)
	affectsConfig := len(keys) == 0
	for _, key := range keys {
		delete(r.keyCache, key)
		if !service.IsNonConfigSettingKey(key) {
			affectsConfig = true
		}
	}
	if affectsConfig {
		r.version.Add(1)
		r.allCache = nil
	}
}

// InvalidateAll clears all cached setting entries (both per-key and GetAll) and
// bumps the cache version so cross-instance invalidation broadcasts immediately
// drop stale values and prevent concurrent singleflight reads from repopulating
// outdated entries.
func (r *settingRepository) InvalidateAll() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.version.Add(1)
	r.keyVersion.Add(1)
	clear(r.keyCache)
	r.allCache = nil
}

func (r *settingRepository) loadSetting(ctx context.Context, key string) (*service.Setting, bool, error) {
	m, err := r.client.Setting.Query().Where(setting.KeyEQ(key)).Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	value, err := decodeSettingValue(m.Key, m.Value)
	if err != nil {
		return nil, false, err
	}
	return &service.Setting{
		ID:        m.ID,
		Key:       m.Key,
		Value:     value,
		UpdatedAt: m.UpdatedAt,
	}, true, nil
}

// GetValueUncached is used by bounded background refreshes of time-sensitive
// gateway policies. It respects the caller's timeout and skips local caches.
func (r *settingRepository) GetValueUncached(ctx context.Context, key string) (string, error) {
	value, found, err := r.loadSetting(ctx, key)
	if err != nil {
		return "", err
	}
	if !found {
		return "", service.ErrSettingNotFound
	}
	return value.Value, nil
}

func settingLoadContext(ctx context.Context) (context.Context, context.CancelFunc) {
	base := context.WithoutCancel(ctx)
	return context.WithTimeout(base, settingQueryTimeout)
}

func (r *settingRepository) Get(ctx context.Context, key string) (*service.Setting, error) {
	if entry, ok := r.peekKeyCache(key); ok {
		if !entry.found {
			return nil, service.ErrSettingNotFound
		}
		value := *entry.setting
		return &value, nil
	}

	flightVersion := r.keyCacheVersion()
	flightKey := "setting:" + key + ":" + strconv.FormatUint(flightVersion, 10)
	resultCh := r.loadSingle.DoChan(flightKey, func() (any, error) {
		if entry, ok := r.peekKeyCache(key); ok {
			return entry, nil
		}
		queryCtx, cancel := settingLoadContext(ctx)
		defer cancel()
		value, found, err := r.loadSetting(queryCtx, key)
		if err != nil {
			return nil, err
		}
		entry := settingCacheEntry{
			setting:   value,
			found:     found,
			expiresAt: time.Now().Add(settingCacheTTL).UnixNano(),
		}
		// Acknowledgements saved by another gateway must be visible on the next lookup.
		if found || !service.IsAdminComplianceAcknowledgementKey(key) {
			r.storeKeyCacheIfVersion(key, entry, flightVersion)
		}
		return entry, nil
	})
	var value any
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		value = result.Val
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	entry, ok := value.(settingCacheEntry)
	if !ok || !entry.found {
		return nil, service.ErrSettingNotFound
	}
	result := *entry.setting
	return &result, nil
}

func (r *settingRepository) GetValue(ctx context.Context, key string) (string, error) {
	value, err := r.Get(ctx, key)
	if err != nil {
		return "", err
	}
	return value.Value, nil
}

func (r *settingRepository) Set(ctx context.Context, key, value string) error {
	encoded, err := encodeSettingValue(key, value)
	if err != nil {
		return err
	}
	now := time.Now()
	err = r.client.Setting.
		Create().
		SetKey(key).
		SetValue(encoded).
		SetUpdatedAt(now).
		OnConflictColumns(setting.FieldKey).
		UpdateNewValues().
		Exec(ctx)
	if err == nil {
		r.invalidateKeyCache(key)
	}
	return err
}

// CompareAndSwapValue uses one conditional database write, so concurrent
// replicas cannot replace changes made after the caller's uncached read.
// For an absent key the unique constraint makes initialization atomic too.
func (r *settingRepository) CompareAndSwapValue(ctx context.Context, key string, expected *string, value string) (bool, error) {
	encoded, err := encodeSettingValue(key, value)
	if err != nil {
		return false, err
	}
	now := time.Now()
	// 敏感键的库内可能是密文：明文 expected 无法直接做等值 WHERE。
	// 改为「读原始值 + 解密比较 + 以原始值作为条件」保持同一条条件写语义。
	if expected != nil && settingValueEncryptedAtRest(key) {
		raw, found, rawErr := r.settingRawValue(ctx, key)
		if rawErr != nil {
			return false, rawErr
		}
		if !found {
			r.invalidateKeyCache(key)
			return false, nil
		}
		current, decErr := decodeSettingValue(key, raw)
		if decErr != nil {
			return false, decErr
		}
		if current != *expected {
			r.invalidateKeyCache(key)
			return false, nil
		}
		count, updateErr := r.client.Setting.Update().
			Where(setting.KeyEQ(key), setting.ValueEQ(raw)).
			SetValue(encoded).SetUpdatedAt(now).Save(ctx)
		if updateErr != nil {
			return false, updateErr
		}
		r.invalidateKeyCache(key)
		return count == 1, nil
	}
	if expected == nil {
		_, err := r.client.Setting.Create().SetKey(key).SetValue(encoded).SetUpdatedAt(now).
			OnConflictColumns(setting.FieldKey).DoNothing().ID(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			r.invalidateKeyCache(key)
			return false, nil
		}
		if err != nil {
			return false, err
		}
	} else {
		count, err := r.client.Setting.Update().Where(setting.KeyEQ(key), setting.ValueEQ(*expected)).
			SetValue(encoded).SetUpdatedAt(now).Save(ctx)
		if err != nil {
			return false, err
		}
		if count != 1 {
			r.invalidateKeyCache(key)
			return false, nil
		}
	}
	r.invalidateKeyCache(key)
	return true, nil
}

func (r *settingRepository) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	if len(keys) == 0 {
		return map[string]string{}, nil
	}

	result := make(map[string]string, len(keys))
	var missing []string
	var seenMissing map[string]struct{}
	nowNano := time.Now().UnixNano()
	r.mu.RLock()
	for _, key := range keys {
		if entry, ok := r.keyCache[key]; ok && nowNano < entry.expiresAt {
			if entry.found {
				result[key] = entry.setting.Value
			}
			continue
		}
		if seenMissing == nil {
			seenMissing = make(map[string]struct{}, len(keys))
			missing = make([]string, 0, len(keys))
		}
		if _, seen := seenMissing[key]; !seen {
			seenMissing[key] = struct{}{}
			missing = append(missing, key)
		}
	}
	r.mu.RUnlock()
	if len(missing) == 0 {
		return result, nil
	}

	// Canonicalize the key set so callers that request the same settings in a
	// different order still share one in-flight query.
	flightKeys := append([]string(nil), missing...)
	sort.Strings(flightKeys)
	flightVersion := r.keyCacheVersion()
	flightKey := "setting-multi:" + strconv.FormatUint(flightVersion, 10) + ":" + strings.Join(flightKeys, "\x00")
	resultCh := r.loadSingle.DoChan(flightKey, func() (any, error) {
		remaining := make([]string, 0, len(missing))
		checkNano := time.Now().UnixNano()
		r.mu.RLock()
		for _, key := range missing {
			if entry, ok := r.keyCache[key]; !ok || checkNano >= entry.expiresAt {
				remaining = append(remaining, key)
			}
		}
		r.mu.RUnlock()
		if len(remaining) == 0 {
			return map[string]string{}, nil
		}
		queryCtx, cancel := settingLoadContext(ctx)
		defer cancel()
		settings, err := r.client.Setting.Query().Where(setting.KeyIn(remaining...)).All(queryCtx)
		if err != nil {
			return nil, err
		}
		values := make(map[string]string, len(settings))
		expiresAt := time.Now().Add(settingCacheTTL).UnixNano()
		batchEntries := make(map[string]settingCacheEntry, len(remaining))
		for _, m := range settings {
			value, decErr := decodeSettingValue(m.Key, m.Value)
			if decErr != nil {
				return nil, decErr
			}
			values[m.Key] = value
			batchEntries[m.Key] = settingCacheEntry{
				setting:   &service.Setting{ID: m.ID, Key: m.Key, Value: value, UpdatedAt: m.UpdatedAt},
				found:     true,
				expiresAt: expiresAt,
			}
		}
		for _, key := range remaining {
			if _, ok := batchEntries[key]; !ok {
				batchEntries[key] = settingCacheEntry{found: false, expiresAt: expiresAt}
			}
		}
		r.storeMultipleKeyCacheIfVersion(batchEntries, flightVersion)
		return values, nil
	})
	var loaded any
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		loaded = result.Val
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if values, ok := loaded.(map[string]string); ok {
		for key, value := range values {
			result[key] = value
		}
	}
	// A caller queued behind another batch may have received an empty result
	// because that batch populated the cache while it waited. Re-read all
	// originally missing keys under a single RLock so the method still returns a complete map.
	recheckNano := time.Now().UnixNano()
	r.mu.RLock()
	for _, key := range missing {
		if _, exists := result[key]; exists {
			continue
		}
		if entry, ok := r.keyCache[key]; ok && recheckNano < entry.expiresAt && entry.found {
			result[key] = entry.setting.Value
		}
	}
	r.mu.RUnlock()
	return result, nil
}

func (r *settingRepository) SetMultiple(ctx context.Context, settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}

	now := time.Now()
	builders := make([]*ent.SettingCreate, 0, len(settings))
	for key, value := range settings {
		encoded, encErr := encodeSettingValue(key, value)
		if encErr != nil {
			return encErr
		}
		builders = append(builders, r.client.Setting.Create().SetKey(key).SetValue(encoded).SetUpdatedAt(now))
	}
	err := r.client.Setting.
		CreateBulk(builders...).
		OnConflictColumns(setting.FieldKey).
		UpdateNewValues().
		Exec(ctx)
	if err == nil {
		keys := make([]string, 0, len(settings))
		for key := range settings {
			keys = append(keys, key)
		}
		r.InvalidateKeys(keys...)
	}
	return err
}

func (r *settingRepository) GetAll(ctx context.Context) (map[string]string, error) {
	r.mu.RLock()
	if r.allCache != nil && time.Now().UnixNano() < r.allCache.expiresAt {
		values := cloneSettingValues(r.allCache.values)
		r.mu.RUnlock()
		return values, nil
	}
	r.mu.RUnlock()

	flightVersion := r.cacheVersion()
	flightKey := "setting-all:" + strconv.FormatUint(flightVersion, 10)
	resultCh := r.loadSingle.DoChan(flightKey, func() (any, error) {
		r.mu.RLock()
		if r.allCache != nil && time.Now().UnixNano() < r.allCache.expiresAt {
			values := cloneSettingValues(r.allCache.values)
			r.mu.RUnlock()
			return values, nil
		}
		r.mu.RUnlock()

		queryCtx, cancel := settingLoadContext(ctx)
		defer cancel()
		// settings 表里 98% 的行是邮件投递台账（每封邮件一条、每个收件人哈希一条），
		// 不是配置，而且全部通过 GetValue 按键读取。GetAll 只应返回真正的配置，
		// 否则每次缓存未命中都要多读约 1.7 万行、并克隆一个同等规模的 map。
		settings, err := r.client.Setting.Query().
			Where(setting.Not(setting.Or(recordKeyPrefixPredicates()...))).
			All(queryCtx)
		if err != nil {
			return nil, err
		}
		values := make(map[string]string, len(settings))
		for _, s := range settings {
			value, decErr := decodeSettingValue(s.Key, s.Value)
			if decErr != nil {
				return nil, decErr
			}
			values[s.Key] = value
		}
		r.storeAllCacheIfVersion(&settingAllCacheEntry{
			values:    values,
			expiresAt: time.Now().Add(settingCacheTTL).UnixNano(),
		}, flightVersion)
		return values, nil
	})
	var value any
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		value = result.Val
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	values, ok := value.(map[string]string)
	if !ok {
		return map[string]string{}, nil
	}
	return cloneSettingValues(values), nil
}

// recordKeyPrefixPredicates 把「按记录存储的运行态台账/outbox settings 键」前缀转成 ent 谓词。
// 前缀清单的唯一来源在 service.NonConfigSettingKeyPrefixes。
func recordKeyPrefixPredicates() []predicate.Setting {
	prefixes := service.NonConfigSettingKeyPrefixes()
	preds := make([]predicate.Setting, 0, len(prefixes))
	for _, prefix := range prefixes {
		if strings.TrimSpace(prefix) == "" {
			continue
		}
		preds = append(preds, setting.KeyHasPrefix(prefix))
	}
	return preds
}

func cloneSettingValues(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func (r *settingRepository) Delete(ctx context.Context, key string) error {
	_, err := r.client.Setting.Delete().Where(setting.KeyEQ(key)).Exec(ctx)
	if err == nil {
		r.invalidateKeyCache(key)
	}
	return err
}

// PruneExpiredByKeyPrefix deletes up to limit expired rows under a non-config
// runtime ledger prefix whose updated_at is strictly older than olderThan.
// System configuration prefixes are rejected to prevent accidental data loss.
func (r *settingRepository) PruneExpiredByKeyPrefix(ctx context.Context, prefix string, olderThan time.Time, limit int) (int64, error) {
	if r == nil || r.client == nil {
		return 0, nil
	}
	if !service.IsNonConfigSettingKey(prefix) {
		return 0, fmt.Errorf("refusing to prune non-ledger setting prefix %q", prefix)
	}
	if limit <= 0 {
		return 0, nil
	}
	if limit > settingPruneMaxBatch {
		limit = settingPruneMaxBatch
	}
	rows, err := r.client.Setting.Query().
		Where(setting.KeyHasPrefix(prefix), setting.UpdatedAtLT(olderThan)).
		Order(ent.Asc(setting.FieldUpdatedAt), ent.Asc(setting.FieldID)).
		Limit(limit).
		Select(setting.FieldID, setting.FieldKey).
		All(ctx)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	ids := make([]int64, 0, len(rows))
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
		keys = append(keys, row.Key)
	}
	deleted, err := r.client.Setting.Delete().
		Where(setting.IDIn(ids...), setting.UpdatedAtLT(olderThan)).
		Exec(ctx)
	if err != nil {
		return 0, err
	}
	if deleted > 0 {
		r.InvalidateKeys(keys...)
	}
	return int64(deleted), nil
}
