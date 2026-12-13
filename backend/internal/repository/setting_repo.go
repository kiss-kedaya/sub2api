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
	var (
		id        int64
		storedKey string
		rawValue  string
		updatedAt time.Time
	)
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT id, key, value, updated_at FROM settings WHERE key = $1`,
		[]any{key},
		&id, &storedKey, &rawValue, &updatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, err
	}
	value, err := decodeSettingValue(storedKey, rawValue)
	if err != nil {
		return nil, false, err
	}
	return &service.Setting{
		ID:        id,
		Key:       storedKey,
		Value:     value,
		UpdatedAt: updatedAt,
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
	now := time.Now().UTC()
	_, err = clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`,
		key, encoded, now,
	)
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
	now := time.Now().UTC()
	client := clientFromContext(ctx, r.client)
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
		res, updateErr := client.ExecContext(
			ctx,
			`UPDATE settings SET value = $3, updated_at = $4 WHERE key = $1 AND value = $2`,
			key, raw, encoded, now,
		)
		if updateErr != nil {
			return false, updateErr
		}
		count, affErr := res.RowsAffected()
		if affErr != nil {
			return false, affErr
		}
		r.invalidateKeyCache(key)
		return count == 1, nil
	}
	if expected == nil {
		res, err := client.ExecContext(
			ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, $3) ON CONFLICT (key) DO NOTHING`,
			key, encoded, now,
		)
		if err != nil {
			return false, err
		}
		count, affErr := res.RowsAffected()
		if affErr != nil {
			return false, affErr
		}
		if count == 0 {
			r.invalidateKeyCache(key)
			return false, nil
		}
	} else {
		res, err := client.ExecContext(
			ctx,
			`UPDATE settings SET value = $3, updated_at = $4 WHERE key = $1 AND value = $2`,
			key, *expected, encoded, now,
		)
		if err != nil {
			return false, err
		}
		count, affErr := res.RowsAffected()
		if affErr != nil {
			return false, affErr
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
		args := make([]any, len(remaining))
		for i, k := range remaining {
			args[i] = k
		}
		rows, err := clientFromContext(queryCtx, r.client).QueryContext(
			queryCtx,
			`SELECT id, key, value, updated_at FROM settings WHERE key IN (`+sqlPlaceholders(1, len(remaining))+`)`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		values := make(map[string]string, len(remaining))
		expiresAt := time.Now().Add(settingCacheTTL).UnixNano()
		batchEntries := make(map[string]settingCacheEntry, len(remaining))
		for rows.Next() {
			var (
				id        int64
				key       string
				rawValue  string
				updatedAt time.Time
			)
			if scanErr := rows.Scan(&id, &key, &rawValue, &updatedAt); scanErr != nil {
				return nil, scanErr
			}
			value, decErr := decodeSettingValue(key, rawValue)
			if decErr != nil {
				return nil, decErr
			}
			values[key] = value
			batchEntries[key] = settingCacheEntry{
				setting:   &service.Setting{ID: id, Key: key, Value: value, UpdatedAt: updatedAt},
				found:     true,
				expiresAt: expiresAt,
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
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

	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	now := time.Now().UTC()
	encodedValues := make([]string, len(keys))
	for i, key := range keys {
		encoded, encErr := encodeSettingValue(key, settings[key])
		if encErr != nil {
			return encErr
		}
		encodedValues[i] = encoded
	}

	client := clientFromContext(ctx, r.client)
	const chunkSize = 500
	for start := 0; start < len(keys); start += chunkSize {
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		var sb strings.Builder
		_, _ = sb.WriteString(`INSERT INTO settings (key, value, updated_at) VALUES `)
		args := make([]any, 0, (end-start)*3)
		for i := start; i < end; i++ {
			if i > start {
				_ = sb.WriteByte(',')
			}
			base := (i-start)*3 + 1
			_, _ = fmt.Fprintf(&sb, "($%d,$%d,$%d)", base, base+1, base+2)
			args = append(args, keys[i], encodedValues[i], now)
		}
		_, _ = sb.WriteString(` ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at`)
		if _, err := client.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	r.InvalidateKeys(keys...)
	return nil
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
		query, args := buildGetAllSettingsQuery()
		rows, err := clientFromContext(queryCtx, r.client).QueryContext(queryCtx, query, args...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		values := make(map[string]string)
		for rows.Next() {
			var key, rawValue string
			if scanErr := rows.Scan(&key, &rawValue); scanErr != nil {
				return nil, scanErr
			}
			value, decErr := decodeSettingValue(key, rawValue)
			if decErr != nil {
				return nil, decErr
			}
			values[key] = value
		}
		if err := rows.Err(); err != nil {
			return nil, err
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

// buildGetAllSettingsQuery 构造排除运行态台账前缀的查询 SQL。
// 前缀清单的唯一来源在 service.NonConfigSettingKeyPrefixes。
func buildGetAllSettingsQuery() (string, []any) {
	prefixes := service.NonConfigSettingKeyPrefixes()
	clauses := make([]string, 0, len(prefixes))
	args := make([]any, 0, len(prefixes))
	for _, prefix := range prefixes {
		if strings.TrimSpace(prefix) == "" {
			continue
		}
		args = append(args, escapeLikePattern(prefix)+"%")
		clauses = append(clauses, fmt.Sprintf(`key LIKE $%d ESCAPE '\'`, len(args)))
	}
	if len(clauses) == 0 {
		return `SELECT key, value FROM settings`, nil
	}
	return `SELECT key, value FROM settings WHERE NOT (` + strings.Join(clauses, " OR ") + `)`, args
}

func cloneSettingValues(values map[string]string) map[string]string {
	result := make(map[string]string, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func (r *settingRepository) Delete(ctx context.Context, key string) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(ctx, `DELETE FROM settings WHERE key = $1`, key)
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
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(
		ctx,
		`SELECT id, key FROM settings WHERE key LIKE $1 ESCAPE '\' AND updated_at < $2 ORDER BY updated_at ASC, id ASC LIMIT $3`,
		escapeLikePattern(prefix)+"%", olderThan, limit,
	)
	if err != nil {
		return 0, err
	}
	ids := make([]int64, 0, limit)
	keys := make([]string, 0, limit)
	for rows.Next() {
		var (
			id  int64
			key string
		)
		if scanErr := rows.Scan(&id, &key); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		ids = append(ids, id)
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	delArgs := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		delArgs = append(delArgs, id)
	}
	delArgs = append(delArgs, olderThan)
	res, err := client.ExecContext(
		ctx,
		fmt.Sprintf(`DELETE FROM settings WHERE id IN (%s) AND updated_at < $%d`, sqlPlaceholders(1, len(ids)), len(ids)+1),
		delArgs...,
	)
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if deleted > 0 {
		r.InvalidateKeys(keys...)
	}
	return deleted, nil
}
