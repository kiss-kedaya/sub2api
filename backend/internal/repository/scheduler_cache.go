package repository

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/cespare/xxhash/v2"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

const (
	schedulerBucketSetKey          = "sched:buckets"
	schedulerOutboxWatermarkKey    = "sched:outbox:watermark"
	schedulerAccountPrefix         = "sched:acc:"
	schedulerAccountMetaPrefix     = "sched:meta:"
	schedulerAccountLastUsedPrefix = "sched:acc:last_used:"
	schedulerActivePrefix          = "sched:active:"
	schedulerReadyPrefix           = "sched:ready:"
	schedulerVersionPrefix         = "sched:ver:"
	schedulerEpochPrefix           = "sched:epoch:"
	schedulerRetiredPrefix         = "sched:retired:"
	schedulerSnapshotPrefix        = "sched:"
	schedulerLockPrefix            = "sched:lock:"

	defaultSchedulerSnapshotMGetChunkSize  = 128
	defaultSchedulerSnapshotWriteChunkSize = 256
	defaultSchedulerSnapshotInlineLuaLimit = 256
	schedulerLastUsedUpdateChunkSize       = 256

	// snapshotGraceTTLSeconds 旧快照过期的宽限期（秒）。
	// 替代立即 DEL，让正在读取旧版本的 reader 有足够时间完成 ZRANGE。
	snapshotGraceTTLSeconds = 60

	// schedulerSharedLoadTimeout 是并发合并读取快照的上下文时限，不随单个调用方取消。
	schedulerSharedLoadTimeout = 10 * time.Second
)

const (
	schedulerGroupLifecycleLockPrefix      = "sched:group:lifecycle-lock:"
	schedulerGroupLifecycleOwnerTokenBytes = 16
)

var updateSchedulerLastUsedScript = redis.NewScript(`
local updated = 0
for index = 1, #ARGV do
    local key_index = (index - 1) * 2 + 1
    local candidate = tonumber(ARGV[index])
    if candidate == nil then
        return redis.error_reply('invalid last_used value')
    end
    if redis.call('EXISTS', KEYS[key_index]) == 1 then
        local current = tonumber(redis.call('GET', KEYS[key_index + 1]))
        if current == nil or candidate > current then
            redis.call('SET', KEYS[key_index + 1], ARGV[index])
            updated = updated + 1
        end
    end
end
return updated
`)

var (
	// epoch 标识 bucket writer 的代际，retired key 是持久退休标记。
	// Capture、allocate、activate 都在 Lua 内同时校验两者：-1 表示已退休，-2 表示 epoch 无效或与 token 代际不匹配；
	// allocate 与 activate 的双重校验可拦截快照写入期间发生的 Retire。
	// Retire 仅在首次退休时推进 epoch，Reopen 只清除标记并沿用该代际，因此重复调用保持幂等。
	captureBucketWriteTokenScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then
    return -1
end

local currentEpoch = redis.call('GET', KEYS[1])
if currentEpoch == false then
    redis.call('SET', KEYS[1], '1')
    return 1
end

local parsedEpoch = tonumber(currentEpoch)
if parsedEpoch == nil or parsedEpoch < 1 then
    return -2
end
return parsedEpoch
`)

	allocateSnapshotVersionScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then
    return -1
end

local currentEpoch = tonumber(redis.call('GET', KEYS[1]))
local expectedEpoch = tonumber(ARGV[1])
if currentEpoch == nil or expectedEpoch == nil or currentEpoch ~= expectedEpoch then
    return -2
end

return redis.call('INCR', KEYS[3])
`)

	retireBucketScript = redis.NewScript(`
local retired = redis.call('GET', KEYS[2])
local currentEpoch = tonumber(redis.call('GET', KEYS[1])) or 0

if retired == false then
    currentEpoch = currentEpoch + 1
    if currentEpoch < 1 then
        currentEpoch = 1
    end
    redis.call('SET', KEYS[1], tostring(currentEpoch))
    redis.call('SET', KEYS[2], tostring(currentEpoch))
elseif currentEpoch < 1 then
    currentEpoch = tonumber(retired) or 1
    redis.call('SET', KEYS[1], tostring(currentEpoch))
end

redis.call('SREM', KEYS[3], ARGV[1])
local currentActive = redis.call('GET', KEYS[5])
if currentActive ~= false then
    redis.call('EXPIRE', ARGV[2] .. currentActive, tonumber(ARGV[3]))
end
redis.call('DEL', KEYS[4], KEYS[5])
return currentEpoch
`)

	reopenBucketScript = redis.NewScript(`
local currentEpochRaw = redis.call('GET', KEYS[1])
local currentEpoch = tonumber(currentEpochRaw)
local retiredEpochRaw = redis.call('GET', KEYS[2])

if retiredEpochRaw == false then
    if currentEpochRaw == false then
        redis.call('SET', KEYS[1], '1')
        return 1
    end
    if currentEpoch == nil or currentEpoch < 1 then
        return -2
    end
    return currentEpoch
end

local retiredEpoch = tonumber(retiredEpochRaw)
if retiredEpoch == nil or retiredEpoch < 1 then
    return -2
end
if currentEpoch == nil or currentEpoch < retiredEpoch then
    currentEpoch = retiredEpoch
end

redis.call('SET', KEYS[1], tostring(currentEpoch))
redis.call('DEL', KEYS[2])
redis.call('SREM', KEYS[3], ARGV[1])
local currentActive = redis.call('GET', KEYS[5])
if currentActive ~= false then
    redis.call('EXPIRE', ARGV[2] .. currentActive, tonumber(ARGV[3]))
end
redis.call('DEL', KEYS[4], KEYS[5])
return currentEpoch
`)

	// 释放租约必须先比较所有者令牌再删除，过期持有者的延迟释放不能误删继任租约。
	releaseGroupLifecycleLeaseScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
    return redis.call('DEL', KEYS[1])
end
return 0
`)

	// activateSnapshotScript 原子 CAS 切换快照版本。
	// 仅当新版本号 >= 当前激活版本时才切换，防止并发写入导致版本回滚。
	// 旧快照使用 EXPIRE 设置宽限期而非立即 DEL，避免与 reader 竞态。
	//
	// KEYS[1] = activeKey     (sched:active:{bucket})
	// KEYS[2] = readyKey      (sched:ready:{bucket})
	// KEYS[3] = bucketSetKey  (sched:buckets)
	// KEYS[4] = snapshotKey   (新写入的快照 key)
	// KEYS[5] = epochKey
	// KEYS[6] = retiredKey
	// ARGV[1] = 新版本号字符串
	// ARGV[2] = bucket 字符串 (用于 SADD)
	// ARGV[3] = 快照 key 前缀 (用于构造旧快照 key)
	// ARGV[4] = 宽限期 TTL 秒数
	// ARGV[5] = writer epoch
	//
	// 返回 1 = 已激活, 0 = 版本过旧未激活
	activateSnapshotScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[6]) == 1 then
    redis.call('DEL', KEYS[4])
    return -1
end

local currentEpoch = tonumber(redis.call('GET', KEYS[5]))
local expectedEpoch = tonumber(ARGV[5])
if currentEpoch == nil or expectedEpoch == nil or currentEpoch ~= expectedEpoch then
    redis.call('DEL', KEYS[4])
    return -2
end

local currentActive = redis.call('GET', KEYS[1])
local newVersion = tonumber(ARGV[1])

if currentActive ~= false then
	local curVersion = tonumber(currentActive)
	if curVersion and newVersion < curVersion then
		redis.call('DEL', KEYS[4])
		return 0
	end
end

redis.call('SET', KEYS[1], ARGV[1])
redis.call('SET', KEYS[2], '1')
redis.call('SADD', KEYS[3], ARGV[2])

if currentActive ~= false and currentActive ~= ARGV[1] then
	redis.call('EXPIRE', ARGV[3] .. currentActive, tonumber(ARGV[4]))
end

return 1
`)

	// getSnapshotInlineScript collapses ready + active + ZRANGE (and up to
	// inlineLimit meta/last_used GETs) into a single Redis round-trip so
	// cross-region replicas avoid 3-5 serial RTTs per bucket.
	// Key prefixes are passed in KEYS[3..5] so Redis key-prefix hooks (e.g.
	// integration test namespaces) rewrite them identically to KEYS[1..2].
	// Return format:
	//   {0[, active]}                           -> not ready / missing metadata (miss)
	//   {1, active}                             -> ready but empty snapshot (miss)
	//   {2, active, id1, id2, ...}              -> large snapshot (> inlineLimit); caller pipelines MGETs
	//   {3, active, meta1, last1, meta2, ...}   -> complete snapshot payload inline (1 RTT)
	getSnapshotInlineScript = redis.NewScript(`
local ready = redis.call('GET', KEYS[1])
if ready ~= '1' then
    return {0}
end

local active = redis.call('GET', KEYS[2])
if not active or active == '' then
    return {0}
end

local ids = redis.call('ZRANGE', KEYS[3] .. active, 0, -1)
local count = #ids
if count == 0 then
    return {1, active}
end

local inlineLimit = tonumber(ARGV[1]) or 0
if inlineLimit > 0 and count <= inlineLimit then
    local out = {3, active}
    local pos = 3
    for i = 1, count do
        local id = ids[i]
        local meta = redis.call('GET', KEYS[4] .. id)
        if meta == false then
            return {0, active}
        end
        local lastUsed = redis.call('GET', KEYS[5] .. id)
        out[pos] = meta
        out[pos + 1] = lastUsed
        pos = pos + 2
    end
    return out
end

local out = {2, active}
for i = 1, count do
    out[i + 2] = ids[i]
end
return out
`)
)

type schedulerSnapshotFlightResult struct {
	accounts []*service.Account
	active   string
	flightID uint64
}

type schedulerCache struct {
	rdb            *redis.Client
	mgetChunkSize  int
	writeChunkSize int

	// snapshotLoads 合并同一 bucket 的并发快照读取。
	snapshotLoads singleflight.Group
	// activeChecks 合并同一 flightID 跟随者的活跃版本复核，避免并发击穿放大为多次 GET。
	activeChecks     singleflight.Group
	snapshotFlightID atomic.Uint64
}

func NewSchedulerCache(rdb *redis.Client) service.SchedulerCache {
	return newSchedulerCacheWithChunkSizes(rdb, defaultSchedulerSnapshotMGetChunkSize, defaultSchedulerSnapshotWriteChunkSize)
}

func newSchedulerCacheWithChunkSizes(rdb *redis.Client, mgetChunkSize, writeChunkSize int) service.SchedulerCache {
	if mgetChunkSize <= 0 {
		mgetChunkSize = defaultSchedulerSnapshotMGetChunkSize
	}
	if writeChunkSize <= 0 {
		writeChunkSize = defaultSchedulerSnapshotWriteChunkSize
	}
	return &schedulerCache{
		rdb:            rdb,
		mgetChunkSize:  mgetChunkSize,
		writeChunkSize: writeChunkSize,
	}
}

func (c *schedulerCache) GetSnapshot(ctx context.Context, bucket service.SchedulerBucket) ([]*service.Account, bool, error) {
	const maxStaleFollowerRetries = 2
	loadKey := bucket.String()
	for attempt := 0; attempt <= maxStaleFollowerRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		var isLeader atomic.Bool
		loadCtx := context.WithoutCancel(ctx)
		results := c.snapshotLoads.DoChan(loadKey, recoverSchedulerSharedLoad("scheduler snapshot load", func() (any, error) {
			isLeader.Store(true)
			flightID := c.snapshotFlightID.Add(1)
			sharedCtx, cancel := context.WithTimeout(loadCtx, schedulerSharedLoadTimeout)
			defer cancel()
			accounts, active, hit, err := c.loadSnapshotInline(sharedCtx, bucket)
			if err != nil {
				return nil, err
			}
			if !hit {
				return schedulerSnapshotFlightResult{active: active, flightID: flightID}, nil
			}
			return schedulerSnapshotFlightResult{accounts: accounts, active: active, flightID: flightID}, nil
		}))
		var result singleflight.Result
		select {
		case result = <-results:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
		if result.Err != nil {
			return nil, false, result.Err
		}
		loaded, _ := result.Val.(schedulerSnapshotFlightResult)
		// Leader issued the Redis read after entering GetSnapshot, so its
		// observation is already linearizable without an extra round-trip.
		// Followers that joined an in-flight load confirm the current active
		// version (coalesced per flightID) so a newer activation or retirement
		// cannot be masked by an earlier version's payload.
		if !isLeader.Load() {
			currentActive, checkErr := c.confirmActiveVersion(ctx, bucket, loaded.flightID)
			if checkErr != nil {
				return nil, false, checkErr
			}
			if currentActive != loaded.active {
				continue
			}
		}
		if loaded.accounts == nil {
			return nil, false, nil
		}
		if !result.Shared {
			return loaded.accounts, true, nil
		}
		// 并发合并命中时为每个等待方提供独立副本，防止调用方原地修改嵌套 map/指针互相污染。
		cloned := make([]*service.Account, len(loaded.accounts))
		for i, acc := range loaded.accounts {
			cloned[i] = cloneDecodedCachedAccount(acc)
		}
		return cloned, true, nil
	}
	// After repeated consecutive mid-flight version flips, bypass shared flights
	// and perform a direct read so the caller observes a linearizable snapshot.
	accounts, _, hit, err := c.loadSnapshotInline(ctx, bucket)
	return accounts, hit, err
}

func (c *schedulerCache) confirmActiveVersion(ctx context.Context, bucket service.SchedulerBucket, flightID uint64) (string, error) {
	checkKey := fmt.Sprintf("%s\x00%d", bucket.String(), flightID)
	checkCtx := context.WithoutCancel(ctx)
	results := c.activeChecks.DoChan(checkKey, recoverSchedulerSharedLoad("scheduler active version confirm", func() (any, error) {
		sharedCtx, cancel := context.WithTimeout(checkCtx, schedulerSharedLoadTimeout)
		defer cancel()
		val, err := c.rdb.Get(sharedCtx, schedulerBucketKey(schedulerActivePrefix, bucket)).Result()
		if err == redis.Nil {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return val, nil
	}))
	select {
	case result := <-results:
		if result.Err != nil {
			return "", result.Err
		}
		val, _ := result.Val.(string)
		return val, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *schedulerCache) loadSnapshotInline(ctx context.Context, bucket service.SchedulerBucket) ([]*service.Account, string, bool, error) {
	snapshotKeyPrefix := fmt.Sprintf("%s%d:%s:%s:v", schedulerSnapshotPrefix, bucket.GroupID, bucket.Platform, bucket.Mode)
	raw, err := getSnapshotInlineScript.Run(
		ctx,
		c.rdb,
		[]string{
			schedulerBucketKey(schedulerReadyPrefix, bucket),
			schedulerBucketKey(schedulerActivePrefix, bucket),
			snapshotKeyPrefix,
			schedulerAccountMetaPrefix,
			schedulerAccountLastUsedPrefix,
		},
		defaultSchedulerSnapshotInlineLuaLimit,
	).Result()
	if err == redis.Nil {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}
	status, active, ids, pairs, err := parseSnapshotScriptReply(raw)
	if err != nil {
		return nil, "", false, err
	}
	switch status {
	case 0, 1:
		// 未就绪或空快照均视为缓存未命中，保持与原有回退语义一致。
		return nil, active, false, nil
	case 3:
		accounts, hit, decErr := decodeInlineSnapshotPairs(pairs)
		return accounts, active, hit, decErr
	case 2:
		accounts, hit, decErr := c.decodeSnapshotFromIDs(ctx, ids)
		return accounts, active, hit, decErr
	default:
		return nil, "", false, fmt.Errorf("unexpected scheduler snapshot script status %d", status)
	}
}

// GetSnapshotsBatch reads multiple buckets in a single pipelined Redis round-trip
// (plus one optional pipelined MGET round-trip only for buckets exceeding the
// inline Lua limit). Empty or unready buckets are reported with hit=false.
func (c *schedulerCache) GetSnapshotsBatch(
	ctx context.Context,
	buckets []service.SchedulerBucket,
) (map[service.SchedulerBucket][]*service.Account, map[service.SchedulerBucket]bool, error) {
	snapshots := make(map[service.SchedulerBucket][]*service.Account, len(buckets))
	hits := make(map[service.SchedulerBucket]bool, len(buckets))
	if len(buckets) == 0 {
		return snapshots, hits, nil
	}
	if len(buckets) == 1 {
		accounts, hit, err := c.GetSnapshot(ctx, buckets[0])
		if err != nil {
			return nil, nil, err
		}
		if hit {
			snapshots[buckets[0]] = accounts
			hits[buckets[0]] = true
		}
		return snapshots, hits, nil
	}

	unique := make([]service.SchedulerBucket, 0, len(buckets))
	seen := make(map[service.SchedulerBucket]struct{}, len(buckets))
	for _, b := range buckets {
		if _, exists := seen[b]; exists {
			continue
		}
		seen[b] = struct{}{}
		unique = append(unique, b)
	}

	execBatch := func() ([]*redis.Cmd, error) {
		pipe := c.rdb.Pipeline()
		cmds := make([]*redis.Cmd, len(unique))
		for i, bucket := range unique {
			snapshotKeyPrefix := fmt.Sprintf("%s%d:%s:%s:v", schedulerSnapshotPrefix, bucket.GroupID, bucket.Platform, bucket.Mode)
			cmds[i] = getSnapshotInlineScript.EvalSha(
				ctx,
				pipe,
				[]string{
					schedulerBucketKey(schedulerReadyPrefix, bucket),
					schedulerBucketKey(schedulerActivePrefix, bucket),
					snapshotKeyPrefix,
					schedulerAccountMetaPrefix,
					schedulerAccountLastUsedPrefix,
				},
				defaultSchedulerSnapshotInlineLuaLimit,
			)
		}
		_, err := pipe.Exec(ctx)
		return cmds, err
	}

	cmds, err := execBatch()
	if err != nil && strings.Contains(err.Error(), "NOSCRIPT") {
		if loadErr := getSnapshotInlineScript.Load(ctx, c.rdb).Err(); loadErr != nil {
			return nil, nil, loadErr
		}
		cmds, err = execBatch()
	}
	if err != nil && err != redis.Nil {
		return nil, nil, err
	}

	type overflowItem struct {
		bucket service.SchedulerBucket
		ids    []string
	}
	var overflow []overflowItem

	for i, bucket := range unique {
		raw, cmdErr := cmds[i].Result()
		if cmdErr == redis.Nil {
			continue
		}
		if cmdErr != nil {
			return nil, nil, cmdErr
		}
		status, _, ids, pairs, parseErr := parseSnapshotScriptReply(raw)
		if parseErr != nil {
			return nil, nil, parseErr
		}
		switch status {
		case 0, 1:
			continue
		case 3:
			accounts, hit, decErr := decodeInlineSnapshotPairs(pairs)
			if decErr != nil {
				return nil, nil, decErr
			}
			if hit {
				snapshots[bucket] = accounts
				hits[bucket] = true
			}
		case 2:
			overflow = append(overflow, overflowItem{bucket: bucket, ids: ids})
		}
	}

	if len(overflow) == 0 {
		return snapshots, hits, nil
	}

	// Fetch all large buckets' metadata and last_used side keys in one shared pipeline.
	chunkSize := c.mgetChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultSchedulerSnapshotMGetChunkSize
	}
	type overflowCmds struct {
		bucket       service.SchedulerBucket
		metaCmds     []*redis.SliceCmd
		lastUsedCmds []*redis.SliceCmd
		count        int
	}
	pipe := c.rdb.Pipeline()
	pending := make([]overflowCmds, len(overflow))
	for i, item := range overflow {
		metaKeys := make([]string, len(item.ids))
		lastUsedKeys := make([]string, len(item.ids))
		for j, id := range item.ids {
			metaKeys[j] = schedulerAccountMetaKey(id)
			lastUsedKeys[j] = schedulerLastUsedKey(id)
		}
		entry := overflowCmds{bucket: item.bucket, count: len(item.ids)}
		for start := 0; start < len(metaKeys); start += chunkSize {
			end := start + chunkSize
			if end > len(metaKeys) {
				end = len(metaKeys)
			}
			entry.metaCmds = append(entry.metaCmds, pipe.MGet(ctx, metaKeys[start:end]...))
			entry.lastUsedCmds = append(entry.lastUsedCmds, pipe.MGet(ctx, lastUsedKeys[start:end]...))
		}
		pending[i] = entry
	}
	if _, pipeErr := pipe.Exec(ctx); pipeErr != nil {
		return nil, nil, pipeErr
	}

	for _, entry := range pending {
		metaValues := make([]any, 0, entry.count)
		lastUsedValues := make([]any, 0, entry.count)
		for _, cmd := range entry.metaCmds {
			part, cmdErr := cmd.Result()
			if cmdErr != nil {
				return nil, nil, cmdErr
			}
			metaValues = append(metaValues, part...)
		}
		for _, cmd := range entry.lastUsedCmds {
			part, cmdErr := cmd.Result()
			if cmdErr != nil {
				return nil, nil, cmdErr
			}
			lastUsedValues = append(lastUsedValues, part...)
		}
		accounts, hit, decErr := decodeSnapshotAccountSlices(metaValues, lastUsedValues)
		if decErr != nil {
			return nil, nil, decErr
		}
		if hit {
			snapshots[entry.bucket] = accounts
			hits[entry.bucket] = true
		}
	}

	return snapshots, hits, nil
}

func parseSnapshotScriptReply(raw any) (int64, string, []string, []any, error) {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return 0, "", nil, nil, fmt.Errorf("unexpected scheduler snapshot script reply type: %T", raw)
	}
	status, ok := arr[0].(int64)
	if !ok {
		return 0, "", nil, nil, fmt.Errorf("unexpected scheduler snapshot script status type: %T", arr[0])
	}
	var active string
	if len(arr) >= 2 && arr[1] != nil {
		var activeErr error
		active, activeErr = schedulerCachePayload(arr[1])
		if activeErr != nil {
			return 0, "", nil, nil, fmt.Errorf("unexpected scheduler snapshot active type: %T", arr[1])
		}
	}
	switch status {
	case 0, 1:
		return status, active, nil, nil, nil
	case 3:
		if len(arr) < 2 {
			return 0, "", nil, nil, fmt.Errorf("malformed inline scheduler snapshot reply length: %d", len(arr))
		}
		return 3, active, nil, arr[2:], nil
	case 2:
		if len(arr) < 2 {
			return 0, "", nil, nil, fmt.Errorf("malformed overflow scheduler snapshot reply length: %d", len(arr))
		}
		ids := make([]string, 0, len(arr)-2)
		for _, item := range arr[2:] {
			switch v := item.(type) {
			case string:
				ids = append(ids, v)
			case []byte:
				ids = append(ids, string(v))
			default:
				return 0, "", nil, nil, fmt.Errorf("unexpected scheduler snapshot id type: %T", item)
			}
		}
		return 2, active, ids, nil, nil
	default:
		return 0, "", nil, nil, fmt.Errorf("unexpected scheduler snapshot script status: %d", status)
	}
}

func decodeInlineSnapshotPairs(pairs []any) ([]*service.Account, bool, error) {
	if len(pairs)%2 != 0 {
		return nil, false, fmt.Errorf("malformed inline scheduler snapshot reply length: %d", len(pairs))
	}
	accounts := make([]*service.Account, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i] == nil {
			return nil, false, nil
		}
		account, err := decodeCachedAccount(pairs[i])
		if err != nil {
			return nil, false, err
		}
		if err := applySchedulerLastUsed(account, pairs[i+1]); err != nil {
			return nil, false, err
		}
		accounts = append(accounts, account)
	}
	return accounts, true, nil
}

func decodeSnapshotAccountSlices(values, lastUsedValues []any) ([]*service.Account, bool, error) {
	if len(values) != len(lastUsedValues) {
		return nil, false, fmt.Errorf("mismatched scheduler snapshot lengths: meta=%d last_used=%d", len(values), len(lastUsedValues))
	}
	accounts := make([]*service.Account, 0, len(values))
	for i, val := range values {
		if val == nil {
			return nil, false, nil
		}
		account, err := decodeCachedAccount(val)
		if err != nil {
			return nil, false, err
		}
		if err := applySchedulerLastUsed(account, lastUsedValues[i]); err != nil {
			return nil, false, err
		}
		accounts = append(accounts, account)
	}
	return accounts, true, nil
}

// recoverSchedulerSharedLoad 包装合并加载：加载 panic 时记录堆栈并转成错误交给全部等待方。
func recoverSchedulerSharedLoad(name string, load func() (any, error)) func() (any, error) {
	return func() (result any, err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("scheduler shared load panicked", "load", name, "panic", recovered, "stack", string(debug.Stack()))
				result, err = nil, fmt.Errorf("%s panicked: %v", name, recovered)
			}
		}()
		return load()
	}
}

// schedulerCachePayload 取出 Redis 返回的字符串或字节载荷原文。
func schedulerCachePayload(val any) (string, error) {
	switch raw := val.(type) {
	case string:
		return raw, nil
	case []byte:
		return string(raw), nil
	default:
		return "", fmt.Errorf("unexpected account cache type: %T", val)
	}
}

func (c *schedulerCache) decodeSnapshotFromIDs(ctx context.Context, ids []string) ([]*service.Account, bool, error) {
	keys := make([]string, 0, len(ids))
	lastUsedKeys := make([]string, 0, len(ids))
	for _, id := range ids {
		keys = append(keys, schedulerAccountMetaKey(id))
		lastUsedKeys = append(lastUsedKeys, schedulerLastUsedKey(id))
	}
	values, lastUsedValues, err := c.mgetChunkedPair(ctx, keys, lastUsedKeys)
	if err != nil {
		return nil, false, err
	}
	return decodeSnapshotAccountSlices(values, lastUsedValues)
}

func (c *schedulerCache) CaptureBucketWriteToken(ctx context.Context, bucket service.SchedulerBucket) (service.SchedulerBucketWriteToken, error) {
	result, err := captureBucketWriteTokenScript.Run(ctx, c.rdb, []string{
		schedulerBucketKey(schedulerEpochPrefix, bucket),
		schedulerBucketKey(schedulerRetiredPrefix, bucket),
	}).Int64()
	if err != nil {
		return service.SchedulerBucketWriteToken{}, err
	}
	if err := schedulerBucketWriteResultError(result, bucket); err != nil {
		return service.SchedulerBucketWriteToken{}, err
	}
	return service.SchedulerBucketWriteToken{Bucket: bucket, Epoch: result}, nil
}

func (c *schedulerCache) RetireBucket(ctx context.Context, bucket service.SchedulerBucket) error {
	snapshotKeyPrefix := fmt.Sprintf("%s%d:%s:%s:v", schedulerSnapshotPrefix, bucket.GroupID, bucket.Platform, bucket.Mode)
	result, err := retireBucketScript.Run(ctx, c.rdb, []string{
		schedulerBucketKey(schedulerEpochPrefix, bucket),
		schedulerBucketKey(schedulerRetiredPrefix, bucket),
		schedulerBucketSetKey,
		schedulerBucketKey(schedulerReadyPrefix, bucket),
		schedulerBucketKey(schedulerActivePrefix, bucket),
	}, bucket.String(), snapshotKeyPrefix, snapshotGraceTTLSeconds).Int64()
	if err != nil {
		return err
	}
	if result < 1 {
		return fmt.Errorf("retire scheduler bucket %s returned invalid epoch %d", bucket.String(), result)
	}
	c.snapshotLoads.Forget(bucket.String())
	return nil
}

func (c *schedulerCache) ReopenBucket(ctx context.Context, bucket service.SchedulerBucket) (service.SchedulerBucketWriteToken, error) {
	snapshotKeyPrefix := fmt.Sprintf("%s%d:%s:%s:v", schedulerSnapshotPrefix, bucket.GroupID, bucket.Platform, bucket.Mode)
	result, err := reopenBucketScript.Run(ctx, c.rdb, []string{
		schedulerBucketKey(schedulerEpochPrefix, bucket),
		schedulerBucketKey(schedulerRetiredPrefix, bucket),
		schedulerBucketSetKey,
		schedulerBucketKey(schedulerReadyPrefix, bucket),
		schedulerBucketKey(schedulerActivePrefix, bucket),
	}, bucket.String(), snapshotKeyPrefix, snapshotGraceTTLSeconds).Int64()
	if err != nil {
		return service.SchedulerBucketWriteToken{}, err
	}
	if err := schedulerBucketWriteResultError(result, bucket); err != nil {
		return service.SchedulerBucketWriteToken{}, err
	}
	c.snapshotLoads.Forget(bucket.String())
	return service.SchedulerBucketWriteToken{Bucket: bucket, Epoch: result}, nil
}

func (c *schedulerCache) TryAcquireGroupLifecycleLease(ctx context.Context, groupID int64, ttl time.Duration) (service.SchedulerGroupLifecycleLease, bool, error) {
	if groupID <= 0 {
		return service.SchedulerGroupLifecycleLease{}, false, fmt.Errorf("%w: group id must be positive", service.ErrSchedulerGroupLifecycleLeaseInvalid)
	}
	if ttl <= 0 {
		return service.SchedulerGroupLifecycleLease{}, false, fmt.Errorf("%w: ttl must be positive", service.ErrSchedulerGroupLifecycleLeaseInvalid)
	}
	ownerToken, err := newSchedulerGroupLifecycleOwnerToken()
	if err != nil {
		return service.SchedulerGroupLifecycleLease{}, false, err
	}
	acquired, err := c.rdb.SetNX(ctx, schedulerGroupLifecycleLockKey(groupID), ownerToken, ttl).Result()
	if err != nil {
		return service.SchedulerGroupLifecycleLease{}, false, err
	}
	if !acquired {
		return service.SchedulerGroupLifecycleLease{}, false, nil
	}
	return service.SchedulerGroupLifecycleLease{GroupID: groupID, OwnerToken: ownerToken}, true, nil
}

func (c *schedulerCache) ReleaseGroupLifecycleLease(ctx context.Context, lease service.SchedulerGroupLifecycleLease) error {
	if !lease.ValidFor(lease.GroupID) {
		return service.ErrSchedulerGroupLifecycleLeaseInvalid
	}
	result, err := releaseGroupLifecycleLeaseScript.Run(
		ctx,
		c.rdb,
		[]string{schedulerGroupLifecycleLockKey(lease.GroupID)},
		lease.OwnerToken,
	).Int64()
	if err != nil {
		return err
	}
	if result == 0 {
		return fmt.Errorf("%w: group=%d", service.ErrSchedulerGroupLifecycleLeaseLost, lease.GroupID)
	}
	if result != 1 {
		return fmt.Errorf("release scheduler group lifecycle lease returned %d", result)
	}
	return nil
}

func newSchedulerGroupLifecycleOwnerToken() (string, error) {
	raw := make([]byte, schedulerGroupLifecycleOwnerTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate scheduler group lifecycle owner token: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

func (c *schedulerCache) SetSnapshot(ctx context.Context, bucket service.SchedulerBucket, token service.SchedulerBucketWriteToken, accounts []service.Account) error {
	if !token.ValidFor(bucket) {
		return fmt.Errorf("%w: bucket=%s", service.ErrSchedulerBucketWriteFenced, bucket.String())
	}
	// 分配版本与激活指针是两个 fencing 边界；中间写入的数据只有通过第二次校验才能发布。
	version, err := c.allocateSnapshotVersion(ctx, bucket, token)
	if err != nil {
		return err
	}
	// 快照成员最终只依赖可编码账号的有序 ID；直接复用 ID 路径，避免为
	// 随后立即丢弃的完整 Account 再分配一份临时切片。
	if _, err := c.writeSnapshotVersionAndReturnAccountIDs(ctx, bucket, version, accounts); err != nil {
		return err
	}
	return c.activateSnapshotVersion(ctx, bucket, token, version)
}

// SetSnapshotAndReturnAccountIDs 完整发布快照，并返回实际成功编码并写入的有序账号 ID。
// 该可选能力只供同一重建批次复用，返回前仍会完成版本激活与 fencing 校验。
func (c *schedulerCache) SetSnapshotAndReturnAccountIDs(ctx context.Context, bucket service.SchedulerBucket, token service.SchedulerBucketWriteToken, accounts []service.Account) ([]int64, error) {
	if !token.ValidFor(bucket) {
		return nil, fmt.Errorf("%w: bucket=%s", service.ErrSchedulerBucketWriteFenced, bucket.String())
	}
	// 分配版本与激活指针是两个 fencing 边界；中间写入的数据只有通过第二次校验才能发布。
	version, err := c.allocateSnapshotVersion(ctx, bucket, token)
	if err != nil {
		return nil, err
	}
	accountIDs, err := c.writeSnapshotVersionAndReturnAccountIDs(ctx, bucket, version, accounts)
	if err != nil {
		return nil, err
	}
	if err := c.activateSnapshotVersion(ctx, bucket, token, version); err != nil {
		return nil, err
	}
	return accountIDs, nil
}

// SetSnapshotByAccountIDs 复用同批次首次完整写入后得到的账号成员。
// 每个桶仍独立分配版本、写入有序集合并执行激活 fencing，只省略重复的账号 JSON 与全局键写入。
func (c *schedulerCache) SetSnapshotByAccountIDs(ctx context.Context, bucket service.SchedulerBucket, token service.SchedulerBucketWriteToken, accountIDs []int64) error {
	if !token.ValidFor(bucket) {
		return fmt.Errorf("%w: bucket=%s", service.ErrSchedulerBucketWriteFenced, bucket.String())
	}
	version, err := c.allocateSnapshotVersion(ctx, bucket, token)
	if err != nil {
		return err
	}
	if err := c.writeSnapshotAccountIDs(ctx, bucket, version, accountIDs); err != nil {
		return err
	}
	return c.activateSnapshotVersion(ctx, bucket, token, version)
}

func (c *schedulerCache) allocateSnapshotVersion(ctx context.Context, bucket service.SchedulerBucket, token service.SchedulerBucketWriteToken) (string, error) {
	result, err := allocateSnapshotVersionScript.Run(ctx, c.rdb, []string{
		schedulerBucketKey(schedulerEpochPrefix, bucket),
		schedulerBucketKey(schedulerRetiredPrefix, bucket),
		schedulerBucketKey(schedulerVersionPrefix, bucket),
	}, token.Epoch).Int64()
	if err != nil {
		return "", err
	}
	if err := schedulerBucketWriteResultError(result, bucket); err != nil {
		return "", err
	}
	return strconv.FormatInt(result, 10), nil
}

func (c *schedulerCache) writeSnapshotVersionAndReturnAccountIDs(ctx context.Context, bucket service.SchedulerBucket, version string, accounts []service.Account) ([]int64, error) {
	accountIDs, err := c.writeAccountIDs(ctx, accounts)
	if err != nil {
		return nil, err
	}
	if err := c.writeSnapshotAccountIDs(ctx, bucket, version, accountIDs); err != nil {
		return nil, err
	}
	return accountIDs, nil
}

func (c *schedulerCache) writeSnapshotAccountIDs(ctx context.Context, bucket service.SchedulerBucket, version string, accountIDs []int64) error {
	members := schedulerSnapshotMembers(accountIDs)
	return c.writeSnapshotMembers(ctx, bucket, version, members)
}

func schedulerSnapshotMembers(accountIDs []int64) []redis.Z {
	if len(accountIDs) == 0 {
		return nil
	}
	// 使用序号作为 score，保持数据库返回的排序语义；重复 ID 继续交由 Redis ZADD
	// 按最后一个 score 覆盖，与直接从账号切片构造成员时的行为一致。
	members := make([]redis.Z, 0, len(accountIDs))
	for idx, accountID := range accountIDs {
		members = append(members, redis.Z{
			Score:  float64(idx),
			Member: strconv.FormatInt(accountID, 10),
		})
	}
	return members
}

func (c *schedulerCache) writeSnapshotMembers(ctx context.Context, bucket service.SchedulerBucket, version string, members []redis.Z) error {
	if len(members) == 0 {
		return nil
	}
	snapshotKey := schedulerSnapshotKey(bucket, version)
	pipe := c.rdb.Pipeline()
	for start := 0; start < len(members); start += c.writeChunkSize {
		end := start + c.writeChunkSize
		if end > len(members) {
			end = len(members)
		}
		pipe.ZAdd(ctx, snapshotKey, members[start:end]...)
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (c *schedulerCache) activateSnapshotVersion(ctx context.Context, bucket service.SchedulerBucket, token service.SchedulerBucketWriteToken, version string) error {
	snapshotKey := schedulerSnapshotKey(bucket, version)
	// Phase 2: 原子 CAS 切换版本，同时再次校验退休状态与 writer epoch。
	// Lua 脚本保证：仅当新版本 >= 当前激活版本时才切换 active 指针，
	// 防止并发写入导致版本回滚。
	// 旧快照使用 EXPIRE 宽限期而非立即 DEL，避免 reader 竞态。
	activeKey := schedulerBucketKey(schedulerActivePrefix, bucket)
	readyKey := schedulerBucketKey(schedulerReadyPrefix, bucket)
	snapshotKeyPrefix := fmt.Sprintf("%s%d:%s:%s:v", schedulerSnapshotPrefix, bucket.GroupID, bucket.Platform, bucket.Mode)

	keys := []string{
		activeKey,
		readyKey,
		schedulerBucketSetKey,
		snapshotKey,
		schedulerBucketKey(schedulerEpochPrefix, bucket),
		schedulerBucketKey(schedulerRetiredPrefix, bucket),
	}
	args := []any{version, bucket.String(), snapshotKeyPrefix, snapshotGraceTTLSeconds, token.Epoch}

	result, err := activateSnapshotScript.Run(ctx, c.rdb, keys, args...).Int64()
	if err != nil {
		return err
	}
	if err := schedulerBucketWriteResultError(result, bucket); err != nil {
		return err
	}
	if result == 1 {
		c.snapshotLoads.Forget(bucket.String())
	}
	return nil
}

func schedulerBucketWriteResultError(result int64, bucket service.SchedulerBucket) error {
	switch result {
	case -1:
		return fmt.Errorf("%w: bucket=%s", service.ErrSchedulerBucketRetired, bucket.String())
	case -2:
		return fmt.Errorf("%w: bucket=%s", service.ErrSchedulerBucketWriteFenced, bucket.String())
	default:
		return nil
	}
}

func (c *schedulerCache) GetAccount(ctx context.Context, accountID int64) (*service.Account, error) {
	id := strconv.FormatInt(accountID, 10)
	values, err := c.rdb.MGet(ctx, schedulerAccountKey(id), schedulerLastUsedKey(id)).Result()
	if err != nil {
		return nil, err
	}
	if len(values) != 2 || values[0] == nil {
		return nil, nil
	}
	account, err := decodeCachedAccount(values[0])
	if err != nil {
		return nil, err
	}
	if err := applySchedulerLastUsed(account, values[1]); err != nil {
		return nil, err
	}
	return account, nil
}

func (c *schedulerCache) SetAccount(ctx context.Context, account *service.Account) error {
	if account == nil || account.ID <= 0 {
		return nil
	}
	accountIDs, err := c.writeAccountIDs(ctx, []service.Account{*account})
	if err != nil {
		return err
	}
	if len(accountIDs) == 0 {
		return c.DeleteAccount(ctx, account.ID)
	}
	return nil
}

// SetAccounts publishes account and metadata payloads using the same bounded
// pipeline as snapshot rebuilds. Last-used side keys remain untouched, so a
// lagging refresh cannot overwrite a newer scheduler update.
func (c *schedulerCache) SetAccounts(ctx context.Context, accounts []service.Account) error {
	if len(accounts) == 0 {
		return nil
	}
	_, err := c.writeAccountIDs(ctx, accounts)
	return err
}

func (c *schedulerCache) DeleteAccount(ctx context.Context, accountID int64) error {
	if accountID <= 0 {
		return nil
	}
	id := strconv.FormatInt(accountID, 10)
	return c.rdb.Del(ctx, schedulerAccountKey(id), schedulerAccountMetaKey(id), schedulerLastUsedKey(id)).Err()
}

func (c *schedulerCache) UpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error {
	if len(updates) == 0 {
		return nil
	}

	type lastUsedBatch struct {
		keys []string
		args []any
	}

	var (
		batches    []lastUsedBatch
		invalidIDs []string
	)
	keys := make([]string, 0, schedulerLastUsedUpdateChunkSize*2)
	args := make([]any, 0, schedulerLastUsedUpdateChunkSize)
	flushBatch := func() {
		if len(args) == 0 {
			return
		}
		batches = append(batches, lastUsedBatch{keys: keys, args: args})
		keys = make([]string, 0, schedulerLastUsedUpdateChunkSize*2)
		args = make([]any, 0, schedulerLastUsedUpdateChunkSize)
	}
	for id, usedAt := range updates {
		if id <= 0 {
			continue
		}
		millis, err := schedulerLastUsedMillis(usedAt)
		if err != nil {
			slog.Warn("scheduler cache removes account with unencodable payload",
				"account_id", id,
				"error", err,
			)
			invalidIDs = append(invalidIDs, strconv.FormatInt(id, 10))
			continue
		}
		idText := strconv.FormatInt(id, 10)
		keys = append(keys, schedulerAccountKey(idText), schedulerLastUsedKey(idText))
		args = append(args, millis)
		if len(args) >= schedulerLastUsedUpdateChunkSize {
			flushBatch()
		}
	}
	flushBatch()
	if len(batches) == 0 && len(invalidIDs) == 0 {
		return nil
	}

	pipe := c.rdb.Pipeline()
	for _, idText := range invalidIDs {
		pipe.Del(ctx, schedulerAccountKey(idText), schedulerAccountMetaKey(idText), schedulerLastUsedKey(idText))
	}
	cmds := make([]*redis.Cmd, len(batches))
	for i, batch := range batches {
		cmds[i] = updateSchedulerLastUsedScript.EvalSha(ctx, pipe, batch.keys, batch.args...)
	}
	_, err := pipe.Exec(ctx)
	if err == nil {
		return nil
	}
	if !redis.HasErrorPrefix(err, "NOSCRIPT") && !strings.Contains(err.Error(), "NOSCRIPT") {
		return err
	}

	// Script cache was cold or flushed: load once, then replay only the batches
	// that failed with NOSCRIPT via EvalSha.
	if loadErr := updateSchedulerLastUsedScript.Load(ctx, c.rdb).Err(); loadErr != nil {
		return loadErr
	}
	retryPipe := c.rdb.Pipeline()
	retried := 0
	for i, batch := range batches {
		cmdErr := cmds[i].Err()
		if cmdErr == nil {
			continue
		}
		if !redis.HasErrorPrefix(cmdErr, "NOSCRIPT") && !strings.Contains(cmdErr.Error(), "NOSCRIPT") {
			return cmdErr
		}
		updateSchedulerLastUsedScript.EvalSha(ctx, retryPipe, batch.keys, batch.args...)
		retried++
	}
	if retried == 0 {
		return nil
	}
	_, retryErr := retryPipe.Exec(ctx)
	return retryErr
}

func (c *schedulerCache) TryLockBucket(ctx context.Context, bucket service.SchedulerBucket, ttl time.Duration) (bool, error) {
	key := schedulerBucketKey(schedulerLockPrefix, bucket)
	return c.rdb.SetNX(ctx, key, time.Now().UnixNano(), ttl).Result()
}

func (c *schedulerCache) UnlockBucket(ctx context.Context, bucket service.SchedulerBucket) error {
	key := schedulerBucketKey(schedulerLockPrefix, bucket)
	return c.rdb.Del(ctx, key).Err()
}

func (c *schedulerCache) ListBuckets(ctx context.Context) ([]service.SchedulerBucket, error) {
	raw, err := c.rdb.SMembers(ctx, schedulerBucketSetKey).Result()
	if err != nil {
		return nil, err
	}
	out := make([]service.SchedulerBucket, 0, len(raw))
	for _, entry := range raw {
		bucket, ok := service.ParseSchedulerBucket(entry)
		if !ok {
			continue
		}
		out = append(out, bucket)
	}
	return out, nil
}

func (c *schedulerCache) GetOutboxWatermark(ctx context.Context) (int64, error) {
	val, err := c.rdb.Get(ctx, schedulerOutboxWatermarkKey).Result()
	if err == redis.Nil {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return 0, err
	}
	return id, nil
}

func (c *schedulerCache) SetOutboxWatermark(ctx context.Context, id int64) error {
	return c.rdb.Set(ctx, schedulerOutboxWatermarkKey, strconv.FormatInt(id, 10), 0).Err()
}

func schedulerBucketKey(prefix string, bucket service.SchedulerBucket) string {
	return fmt.Sprintf("%s%d:%s:%s", prefix, bucket.GroupID, bucket.Platform, bucket.Mode)
}

func schedulerGroupLifecycleLockKey(groupID int64) string {
	return schedulerGroupLifecycleLockPrefix + strconv.FormatInt(groupID, 10)
}

func schedulerSnapshotKey(bucket service.SchedulerBucket, version string) string {
	return fmt.Sprintf("%s%d:%s:%s:v%s", schedulerSnapshotPrefix, bucket.GroupID, bucket.Platform, bucket.Mode, version)
}

func schedulerAccountKey(id string) string {
	return schedulerAccountPrefix + id
}

func schedulerAccountMetaKey(id string) string {
	return schedulerAccountMetaPrefix + id
}

func schedulerLastUsedKey(id string) string {
	return schedulerAccountLastUsedPrefix + id
}

func ptrTime(t time.Time) *time.Time {
	return &t
}

func schedulerLastUsedMillis(value time.Time) (int64, error) {
	if _, err := value.MarshalJSON(); err != nil {
		return 0, err
	}
	return value.UTC().UnixMilli(), nil
}

func applySchedulerLastUsed(account *service.Account, value any) error {
	if account == nil || value == nil {
		return nil
	}
	var raw string
	switch typed := value.(type) {
	case string:
		raw = typed
	case []byte:
		raw = string(typed)
	default:
		return fmt.Errorf("unexpected last_used cache type: %T", value)
	}
	millis, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid last_used cache value %q: %w", raw, err)
	}
	lastUsedAt := time.UnixMilli(millis).UTC()
	if account.LastUsedAt == nil || lastUsedAt.After(*account.LastUsedAt) {
		account.LastUsedAt = ptrTime(lastUsedAt)
	}
	return nil
}

const (
	decodedAccountCacheShards   = 64
	decodedAccountCachePerShard = 64
	decodedAccountCacheTTL      = 3 * time.Second
	decodedAccountCacheMaxBytes = 64 << 10

	// SchedulerCacheEncryptCredentialsEnv gates writing AES-256-GCM encrypted
	// Credentials envelopes into Redis sched:acc:{id} / sched:meta:{id}.
	// Default false for zero-downtime 2-phase blue-green rollout.
	SchedulerCacheEncryptCredentialsEnv = "SCHEDULER_CACHE_ENCRYPT_CREDENTIALS"
	// SchedulerCacheKeyEnv overrides SUB2API_ATREST_KEY as the key material source
	// for scheduler cache credential encryption.
	SchedulerCacheKeyEnv = "SCHEDULER_CACHE_KEY"

	schedulerCacheCredsEncFieldKey = "_enc"
	schedulerCacheCredsEncPrefix   = "enc:v1:"
	schedulerCacheCredsHKDFInfo    = "sub2api/scheduler-cache/credentials/v1"
)

var (
	errSchedulerCacheCredsNoKey   = errors.New("scheduler cache: encrypted credentials require SCHEDULER_CACHE_KEY or SUB2API_ATREST_KEY")
	errSchedulerCacheCredsDecrypt = errors.New("scheduler cache: encrypted credentials cannot be decrypted")
)

type schedulerCredentialCipher struct {
	aead        cipher.AEAD
	fingerprint string
}

type cachedSchedulerCredentialCipher struct {
	cacheKey string
	cipher   *schedulerCredentialCipher
	err      error
}

var schedulerCredCipherCache atomic.Pointer[cachedSchedulerCredentialCipher]

func schedulerCacheEncryptCredentialsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(SchedulerCacheEncryptCredentialsEnv))) {
	case "true", "1":
		return true
	default:
		return false
	}
}

func resolveSchedulerCredentialCipher() (*schedulerCredentialCipher, error) {
	sourceTag := "sched"
	raw := strings.TrimSpace(os.Getenv(SchedulerCacheKeyEnv))
	if raw == "" {
		sourceTag = "atrest"
		raw = strings.TrimSpace(os.Getenv(atrest.KeyEnv))
	}
	if raw == "" {
		return nil, nil
	}
	cacheKey := sourceTag + "\x00" + raw
	if cached := schedulerCredCipherCache.Load(); cached != nil && cached.cacheKey == cacheKey {
		return cached.cipher, cached.err
	}
	ikm, err := atrest.ParseKey(raw)
	if err != nil {
		res := &cachedSchedulerCredentialCipher{cacheKey: cacheKey, err: fmt.Errorf("scheduler cache credential key: %w", err)}
		schedulerCredCipherCache.Store(res)
		return nil, res.err
	}
	derived, err := hkdf.Key(sha256.New, ikm, nil, schedulerCacheCredsHKDFInfo, 32)
	if err != nil {
		return nil, fmt.Errorf("scheduler cache derive credential key: %w", err)
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, fmt.Errorf("scheduler cache create aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("scheduler cache create gcm: %w", err)
	}
	sum := sha256.Sum256(derived)
	credCipher := &schedulerCredentialCipher{
		aead:        aead,
		fingerprint: hex.EncodeToString(sum[:8]),
	}
	schedulerCredCipherCache.Store(&cachedSchedulerCredentialCipher{
		cacheKey: cacheKey,
		cipher:   credCipher,
	})
	return credCipher, nil
}

func currentSchedulerCredentialKeyFingerprint() string {
	credCipher, err := resolveSchedulerCredentialCipher()
	if err != nil || credCipher == nil {
		return ""
	}
	return credCipher.fingerprint
}

func schedulerCredentialsAAD(accountID int64) []byte {
	return []byte("sched-cred:v1:" + strconv.FormatInt(accountID, 10))
}

func (c *schedulerCredentialCipher) encryptCredentials(accountID int64, creds map[string]any) (map[string]any, error) {
	if len(creds) == 0 {
		return creds, nil
	}
	if c == nil || c.aead == nil {
		return nil, errSchedulerCacheCredsNoKey
	}
	plain, err := json.Marshal(creds)
	if err != nil {
		return nil, fmt.Errorf("marshal scheduler credentials: %w", err)
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate scheduler credentials nonce: %w", err)
	}
	sealed := c.aead.Seal(nil, nonce, plain, schedulerCredentialsAAD(accountID))
	payload := make([]byte, 0, len(nonce)+len(sealed))
	payload = append(payload, nonce...)
	payload = append(payload, sealed...)
	return map[string]any{
		schedulerCacheCredsEncFieldKey: schedulerCacheCredsEncPrefix + base64.StdEncoding.EncodeToString(payload),
	}, nil
}

// decryptSchedulerAccountCredentials decrypts account.Credentials in-place when
// it carries an enc:v1: envelope. Fails closed on missing key, malformed wrapper,
// wrong account AAD, or authentication error, and clears account.Credentials so
// ciphertext can never be exposed as a raw api_key.
func decryptSchedulerAccountCredentials(account *service.Account) (bool, string, error) {
	if account == nil || len(account.Credentials) == 0 {
		return false, "", nil
	}
	rawEnc, hasEncKey := account.Credentials[schedulerCacheCredsEncFieldKey]
	if !hasEncKey {
		for _, val := range account.Credentials {
			if s, ok := val.(string); ok && strings.HasPrefix(s, schedulerCacheCredsEncPrefix) {
				account.Credentials = nil
				return true, "", errSchedulerCacheCredsDecrypt
			}
		}
		return false, "", nil
	}
	if len(account.Credentials) != 1 {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: mixed keys with encrypted credentials", errSchedulerCacheCredsDecrypt)
	}
	encStr, ok := rawEnc.(string)
	if !ok || !strings.HasPrefix(encStr, schedulerCacheCredsEncPrefix) {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: invalid encrypted credentials envelope", errSchedulerCacheCredsDecrypt)
	}
	credCipher, err := resolveSchedulerCredentialCipher()
	if err != nil {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: %v", errSchedulerCacheCredsDecrypt, err)
	}
	if credCipher == nil {
		account.Credentials = nil
		return true, "", errSchedulerCacheCredsNoKey
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encStr, schedulerCacheCredsEncPrefix))
	if err != nil {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: invalid base64 payload", errSchedulerCacheCredsDecrypt)
	}
	nonceSize := credCipher.aead.NonceSize()
	if len(payload) < nonceSize+credCipher.aead.Overhead() {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: payload too short", errSchedulerCacheCredsDecrypt)
	}
	nonce, ciphertext := payload[:nonceSize], payload[nonceSize:]
	plain, err := credCipher.aead.Open(nil, nonce, ciphertext, schedulerCredentialsAAD(account.ID))
	if err != nil {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: authentication failed", errSchedulerCacheCredsDecrypt)
	}
	var decoded map[string]any
	if err := json.Unmarshal(plain, &decoded); err != nil {
		account.Credentials = nil
		return true, "", fmt.Errorf("%w: invalid decrypted credentials json", errSchedulerCacheCredsDecrypt)
	}
	account.Credentials = decoded
	return true, credCipher.fingerprint, nil
}

type decodedAccountCacheEntry struct {
	hash           uint64
	raw            string
	account        *service.Account
	expiresAt      int64
	encrypted      bool
	keyFingerprint string
}

type decodedAccountCacheShard struct {
	mu     sync.RWMutex
	byHash map[uint64]int
	slots  [decodedAccountCachePerShard]decodedAccountCacheEntry
	next   int
}

type decodedAccountSnapshotCache struct {
	shards [decodedAccountCacheShards]decodedAccountCacheShard
}

var globalDecodedAccountCache decodedAccountSnapshotCache

func (c *decodedAccountSnapshotCache) getString(h uint64, raw string, now int64) (*service.Account, bool) {
	s := &c.shards[h&(decodedAccountCacheShards-1)]
	s.mu.RLock()
	var (
		tmpl      *service.Account
		encrypted bool
		entryFP   string
	)
	if idx, ok := s.byHash[h]; ok {
		e := &s.slots[idx]
		if now < e.expiresAt && e.hash == h && e.raw == raw {
			tmpl = e.account
			encrypted = e.encrypted
			entryFP = e.keyFingerprint
		}
	}
	s.mu.RUnlock()
	if tmpl != nil && encrypted {
		if fp := currentSchedulerCredentialKeyFingerprint(); fp == "" || fp != entryFP {
			return nil, false
		}
	}
	return tmpl, encrypted
}

func (c *decodedAccountSnapshotCache) getBytes(h uint64, payload []byte, now int64) (*service.Account, bool) {
	s := &c.shards[h&(decodedAccountCacheShards-1)]
	s.mu.RLock()
	var (
		tmpl      *service.Account
		encrypted bool
		entryFP   string
	)
	if idx, ok := s.byHash[h]; ok {
		e := &s.slots[idx]
		if now < e.expiresAt && e.hash == h && len(e.raw) == len(payload) && e.raw == string(payload) {
			tmpl = e.account
			encrypted = e.encrypted
			entryFP = e.keyFingerprint
		}
	}
	s.mu.RUnlock()
	if tmpl != nil && encrypted {
		if fp := currentSchedulerCredentialKeyFingerprint(); fp == "" || fp != entryFP {
			return nil, false
		}
	}
	return tmpl, encrypted
}

func (c *decodedAccountSnapshotCache) put(h uint64, rawCopy string, tmpl *service.Account, expiresAt int64, encrypted bool, keyFingerprint string) {
	s := &c.shards[h&(decodedAccountCacheShards-1)]
	s.mu.Lock()
	if s.byHash == nil {
		s.byHash = make(map[uint64]int, decodedAccountCachePerShard)
	}
	entry := decodedAccountCacheEntry{
		hash:           h,
		raw:            rawCopy,
		account:        tmpl,
		expiresAt:      expiresAt,
		encrypted:      encrypted,
		keyFingerprint: keyFingerprint,
	}
	if idx, ok := s.byHash[h]; ok {
		s.slots[idx] = entry
		s.mu.Unlock()
		return
	}
	idx := s.next
	s.next = (s.next + 1) & (decodedAccountCachePerShard - 1)
	if old := &s.slots[idx]; old.account != nil {
		if cur, ok := s.byHash[old.hash]; ok && cur == idx {
			delete(s.byHash, old.hash)
		}
	}
	s.slots[idx] = entry
	s.byHash[h] = idx
	s.mu.Unlock()
}

func canCacheDecodedAccount(account *service.Account) bool {
	if account == nil || len(account.Groups) > 0 {
		return false
	}
	for i := range account.AccountGroups {
		if account.AccountGroups[i].Account != nil || account.AccountGroups[i].Group != nil {
			return false
		}
	}
	return true
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneDecodedJSONMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for k, v := range input {
		out[k] = cloneDecodedJSONValue(v)
	}
	return out
}

func cloneDecodedJSONValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneDecodedJSONMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneDecodedJSONValue(item)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(typed))
		for k, v := range typed {
			out[k] = v
		}
		return out
	case []string:
		return slices.Clone(typed)
	default:
		return value
	}
}

// cloneDecodedCachedAccount returns a fully isolated copy of a cached Account
// template so callers (including applySchedulerLastUsed, token refresh, and
// non-thread-safe headerOverrideCache) can mutate any field/map/pointer freely
// without racing with concurrent readers or corrupting the cached snapshot.
func cloneDecodedCachedAccount(src *service.Account) *service.Account {
	if src == nil {
		return nil
	}
	dst := *src
	dst.Notes = clonePtr(src.Notes)
	dst.ProxyID = clonePtr(src.ProxyID)
	dst.ProxyFallbackOriginID = clonePtr(src.ProxyFallbackOriginID)
	dst.ProxyFallbackOriginName = clonePtr(src.ProxyFallbackOriginName)
	dst.RateMultiplier = clonePtr(src.RateMultiplier)
	dst.LoadFactor = clonePtr(src.LoadFactor)
	dst.LastUsedAt = clonePtr(src.LastUsedAt)
	dst.ExpiresAt = clonePtr(src.ExpiresAt)
	dst.RateLimitedAt = clonePtr(src.RateLimitedAt)
	dst.RateLimitResetAt = clonePtr(src.RateLimitResetAt)
	dst.OverloadUntil = clonePtr(src.OverloadUntil)
	dst.TempUnschedulableUntil = clonePtr(src.TempUnschedulableUntil)
	dst.SessionWindowStart = clonePtr(src.SessionWindowStart)
	dst.SessionWindowEnd = clonePtr(src.SessionWindowEnd)
	dst.ParentAccountID = clonePtr(src.ParentAccountID)
	dst.CreatedBy = clonePtr(src.CreatedBy)
	dst.Credentials = cloneDecodedJSONMap(src.Credentials)
	dst.Extra = cloneDecodedJSONMap(src.Extra)
	if src.Proxy != nil {
		p := *src.Proxy
		p.ExpiresAt = clonePtr(src.Proxy.ExpiresAt)
		p.BackupProxyID = clonePtr(src.Proxy.BackupProxyID)
		dst.Proxy = &p
	}
	dst.AccountGroups = slices.Clone(src.AccountGroups)
	dst.GroupIDs = slices.Clone(src.GroupIDs)
	return &dst
}

func decodeCachedAccount(val any) (*service.Account, error) {
	account, _, err := decodeCachedAccountWithMeta(val)
	return account, err
}

func decodeCachedAccountWithMeta(val any) (*service.Account, bool, error) {
	switch raw := val.(type) {
	case string:
		if len(raw) <= decodedAccountCacheMaxBytes {
			h := xxhash.Sum64String(raw)
			now := time.Now().UnixNano()
			if tmpl, encrypted := globalDecodedAccountCache.getString(h, raw, now); tmpl != nil {
				return cloneDecodedCachedAccount(tmpl), encrypted, nil
			}
			var account service.Account
			if err := json.Unmarshal([]byte(raw), &account); err != nil {
				return nil, false, err
			}
			encrypted, keyFP, err := decryptSchedulerAccountCredentials(&account)
			if err != nil {
				return nil, false, err
			}
			if canCacheDecodedAccount(&account) {
				globalDecodedAccountCache.put(h, strings.Clone(raw), &account, now+int64(decodedAccountCacheTTL), encrypted, keyFP)
				return cloneDecodedCachedAccount(&account), encrypted, nil
			}
			return &account, encrypted, nil
		}
		var account service.Account
		if err := json.Unmarshal([]byte(raw), &account); err != nil {
			return nil, false, err
		}
		encrypted, _, err := decryptSchedulerAccountCredentials(&account)
		if err != nil {
			return nil, false, err
		}
		return &account, encrypted, nil
	case []byte:
		if len(raw) <= decodedAccountCacheMaxBytes {
			h := xxhash.Sum64(raw)
			now := time.Now().UnixNano()
			if tmpl, encrypted := globalDecodedAccountCache.getBytes(h, raw, now); tmpl != nil {
				return cloneDecodedCachedAccount(tmpl), encrypted, nil
			}
			var account service.Account
			if err := json.Unmarshal(raw, &account); err != nil {
				return nil, false, err
			}
			encrypted, keyFP, err := decryptSchedulerAccountCredentials(&account)
			if err != nil {
				return nil, false, err
			}
			if canCacheDecodedAccount(&account) {
				globalDecodedAccountCache.put(h, string(raw), &account, now+int64(decodedAccountCacheTTL), encrypted, keyFP)
				return cloneDecodedCachedAccount(&account), encrypted, nil
			}
			return &account, encrypted, nil
		}
		var account service.Account
		if err := json.Unmarshal(raw, &account); err != nil {
			return nil, false, err
		}
		encrypted, _, err := decryptSchedulerAccountCredentials(&account)
		if err != nil {
			return nil, false, err
		}
		return &account, encrypted, nil
	default:
		return nil, false, fmt.Errorf("unexpected account cache type: %T", val)
	}
}

// schedulerAccountCacheWrite 是一个已编码、待写入的账号载荷。
type schedulerAccountCacheWrite struct {
	keyID            string
	fullPlainAccount service.Account
	metaPlainAccount service.Account
	fullPlainPayload []byte
	metaPlainPayload []byte
	fullHasCreds     bool
	metaHasCreds     bool
}

// schedulerCachedAccountPayload 是写前从 Redis 读回的旧载荷；present 为 false 表示键不存在。
type schedulerCachedAccountPayload struct {
	full        string
	fullPresent bool
	meta        string
	metaPresent bool
}

// schedulerAccountCacheChange 描述一个账号相对 Redis 中旧载荷的变化。
type schedulerAccountCacheChange struct {
	fullChanged bool
	metaChanged bool
}

// writeAccountIDs 分块写入整账号与精简记录，返回成功编码并写入的有序账号 ID。
// 写入前按块读回旧载荷（完整记录与精简记录同批 MGET），只写入发生变化的账号：
// 调度刷新反复写入相同内容时不再产生整键 SET，避免 AOF/复制放大。
// 未变化的账号仍返回其 ID，调用方需要的成员列表不因此改变。
// 读取失败时降级为原全量写（fail-open），确保缓存不会停留在旧值。
func (c *schedulerCache) writeAccountIDs(ctx context.Context, accounts []service.Account) ([]int64, error) {
	if len(accounts) == 0 {
		return nil, nil
	}

	encrypt := schedulerCacheEncryptCredentialsEnabled()
	var credCipher *schedulerCredentialCipher
	if encrypt {
		var err error
		credCipher, err = resolveSchedulerCredentialCipher()
		if err != nil {
			return nil, err
		}
		if credCipher == nil {
			return nil, errSchedulerCacheCredsNoKey
		}
	}

	chunkSize := c.writeChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultSchedulerSnapshotWriteChunkSize
	}

	writes := make([]schedulerAccountCacheWrite, 0, len(accounts))
	accountIDs := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		fullAccount, metaAccount, fullPlain, metaPlain, err := marshalSchedulerCacheAccountPlain(account)
		if err != nil {
			slog.Warn("scheduler cache skips account with unencodable payload",
				"account_id", account.ID,
				"error", err,
			)
			continue
		}
		writes = append(writes, schedulerAccountCacheWrite{
			keyID:            strconv.FormatInt(account.ID, 10),
			fullPlainAccount: fullAccount,
			metaPlainAccount: metaAccount,
			fullPlainPayload: fullPlain,
			metaPlainPayload: metaPlain,
			fullHasCreds:     len(fullAccount.Credentials) > 0,
			metaHasCreds:     len(metaAccount.Credentials) > 0,
		})
		// Keep the hot LastUsedAt side key untouched: a lagging snapshot rebuild
		// must not overwrite a newer scheduler update.
		accountIDs = append(accountIDs, account.ID)
	}
	if len(writes) == 0 {
		return accountIDs, nil
	}

	changes, hasChanges := c.planSchedulerAccountWrites(ctx, writes, chunkSize, encrypt)
	if !hasChanges {
		return accountIDs, nil
	}

	for start := 0; start < len(writes); start += chunkSize {
		end := min(start+chunkSize, len(writes))
		chunk := writes[start:end]
		pipe := c.rdb.Pipeline()
		queued := 0
		for offset := range chunk {
			change := changes[start+offset]
			if !change.fullChanged && !change.metaChanged {
				continue
			}
			write := chunk[offset]
			if change.fullChanged {
				payload := write.fullPlainPayload
				if encrypt && write.fullHasCreds {
					var err error
					payload, err = marshalAccountWithEncryptedCredentials(write.fullPlainAccount, credCipher)
					if err != nil {
						return nil, err
					}
				}
				pipe.Set(ctx, schedulerAccountKey(write.keyID), payload, 0)
				queued++
			}
			if change.metaChanged {
				payload := write.metaPlainPayload
				if encrypt && write.metaHasCreds {
					var err error
					payload, err = marshalAccountWithEncryptedCredentials(write.metaPlainAccount, credCipher)
					if err != nil {
						return nil, err
					}
				}
				pipe.Set(ctx, schedulerAccountMetaKey(write.keyID), payload, 0)
				queued++
			}
		}
		if queued == 0 {
			continue
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return nil, err
		}
	}
	return accountIDs, nil
}

// planSchedulerAccountWrites 按块读回旧载荷并标记需要写入的账号。
// 读取失败时把剩余块标记为全量写（fail-open），确保不漏写。
func (c *schedulerCache) planSchedulerAccountWrites(ctx context.Context, writes []schedulerAccountCacheWrite, chunkSize int, encrypt bool) ([]schedulerAccountCacheChange, bool) {
	changes := make([]schedulerAccountCacheChange, len(writes))
	unconditional := false
	hasChanges := false
	for start := 0; start < len(writes); start += chunkSize {
		end := min(start+chunkSize, len(writes))
		chunk := writes[start:end]
		var previous []schedulerCachedAccountPayload
		if !unconditional {
			cached, err := c.readSchedulerAccountPayloads(ctx, chunk)
			if err != nil {
				// 读失败时不能跳过任何账号，否则缓存可能停留在旧值；降级为原全量写。
				slog.Warn("scheduler cache falls back to unconditional account writes", "error", err)
				unconditional = true
			} else {
				previous = cached
			}
		}
		for offset := range chunk {
			change := schedulerAccountCacheChange{fullChanged: true, metaChanged: true}
			if !unconditional {
				cached := previous[offset]
				w := chunk[offset]
				change.fullChanged = schedulerCachedPayloadChanged(cached.fullPresent, cached.full, w.fullPlainPayload, encrypt && w.fullHasCreds)
				change.metaChanged = schedulerCachedPayloadChanged(cached.metaPresent, cached.meta, w.metaPlainPayload, encrypt && w.metaHasCreds)
			}
			changes[start+offset] = change
			if change.fullChanged || change.metaChanged {
				hasChanges = true
			}
		}
	}
	return changes, hasChanges
}

func schedulerCachedPayloadChanged(present bool, cachedRaw string, wantPlain []byte, wantEncrypted bool) bool {
	if !present {
		return true
	}
	if !wantEncrypted {
		return cachedRaw != string(wantPlain)
	}
	decoded, wasEncrypted, err := decodeCachedAccountWithMeta(cachedRaw)
	if err != nil || !wasEncrypted || decoded == nil {
		// Upgrade legacy plaintext or heal undecryptable/rotated ciphertext.
		return true
	}
	canonical, err := json.Marshal(decoded)
	if err != nil {
		return true
	}
	return !bytes.Equal(canonical, wantPlain)
}

// readSchedulerAccountPayloads 读回一批账号的完整与精简记录旧值，键顺序与 writes 一致。
func (c *schedulerCache) readSchedulerAccountPayloads(ctx context.Context, writes []schedulerAccountCacheWrite) ([]schedulerCachedAccountPayload, error) {
	keys := make([]string, 0, len(writes)*2)
	for _, write := range writes {
		keys = append(keys, schedulerAccountKey(write.keyID), schedulerAccountMetaKey(write.keyID))
	}
	values, err := c.mgetChunked(ctx, keys)
	if err != nil {
		return nil, err
	}
	if len(values) != len(keys) {
		return nil, fmt.Errorf("scheduler cache read %d cached payloads for %d keys", len(values), len(keys))
	}
	cached := make([]schedulerCachedAccountPayload, len(writes))
	for index := range writes {
		if raw := values[index*2]; raw != nil {
			payload, err := schedulerCachePayload(raw)
			if err != nil {
				return nil, err
			}
			cached[index].full = payload
			cached[index].fullPresent = true
		}
		if raw := values[index*2+1]; raw != nil {
			payload, err := schedulerCachePayload(raw)
			if err != nil {
				return nil, err
			}
			cached[index].meta = payload
			cached[index].metaPresent = true
		}
	}
	return cached, nil
}

func marshalSchedulerCacheAccountPlain(account service.Account) (service.Account, service.Account, []byte, []byte, error) {
	// Hydration needs account configuration and group membership, not expanded
	// group objects (also repeated in AccountGroups). Keep the caller's graph intact.
	account.Groups = nil
	account.AccountGroups = filterSchedulerAccountGroups(account.AccountGroups)
	fullPayload, err := json.Marshal(account)
	if err != nil {
		return service.Account{}, service.Account{}, nil, nil, fmt.Errorf("marshal account: %w", err)
	}
	metaAccount := buildSchedulerMetadataAccount(account)
	metaPayload, err := json.Marshal(metaAccount)
	if err != nil {
		return service.Account{}, service.Account{}, nil, nil, fmt.Errorf("marshal account metadata: %w", err)
	}
	return account, metaAccount, fullPayload, metaPayload, nil
}

func marshalAccountWithEncryptedCredentials(account service.Account, credCipher *schedulerCredentialCipher) ([]byte, error) {
	if len(account.Credentials) > 0 {
		encCreds, err := credCipher.encryptCredentials(account.ID, account.Credentials)
		if err != nil {
			return nil, err
		}
		account.Credentials = encCreds
	}
	payload, err := json.Marshal(account)
	if err != nil {
		return nil, fmt.Errorf("marshal encrypted account: %w", err)
	}
	return payload, nil
}

func marshalSchedulerCacheAccount(account service.Account) ([]byte, []byte, error) {
	fullAccount, metaAccount, fullPayload, metaPayload, err := marshalSchedulerCacheAccountPlain(account)
	if err != nil {
		return nil, nil, err
	}
	if !schedulerCacheEncryptCredentialsEnabled() {
		return fullPayload, metaPayload, nil
	}
	credCipher, err := resolveSchedulerCredentialCipher()
	if err != nil {
		return nil, nil, err
	}
	if credCipher == nil {
		return nil, nil, errSchedulerCacheCredsNoKey
	}
	if len(fullAccount.Credentials) > 0 {
		fullPayload, err = marshalAccountWithEncryptedCredentials(fullAccount, credCipher)
		if err != nil {
			return nil, nil, err
		}
	}
	if len(metaAccount.Credentials) > 0 {
		metaPayload, err = marshalAccountWithEncryptedCredentials(metaAccount, credCipher)
		if err != nil {
			return nil, nil, err
		}
	}
	return fullPayload, metaPayload, nil
}

func (c *schedulerCache) mgetChunked(ctx context.Context, keys []string) ([]any, error) {
	if len(keys) == 0 {
		return []any{}, nil
	}

	chunkSize := c.mgetChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultSchedulerSnapshotMGetChunkSize
	}
	if len(keys) <= chunkSize {
		return c.rdb.MGet(ctx, keys...).Result()
	}
	// 多个分块的 MGET 放在同一个 pipeline 里，一次往返发出。
	pipe := c.rdb.Pipeline()
	cmds := make([]*redis.SliceCmd, 0, (len(keys)+chunkSize-1)/chunkSize)
	for start := 0; start < len(keys); start += chunkSize {
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		cmds = append(cmds, pipe.MGet(ctx, keys[start:end]...))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	out := make([]any, 0, len(keys))
	for _, cmd := range cmds {
		out = append(out, cmd.Val()...)
	}
	return out, nil
}

func (c *schedulerCache) mgetChunkedPair(ctx context.Context, metaKeys, lastUsedKeys []string) ([]any, []any, error) {
	if len(metaKeys) == 0 {
		return []any{}, []any{}, nil
	}

	chunkSize := c.mgetChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultSchedulerSnapshotMGetChunkSize
	}
	pipe := c.rdb.Pipeline()
	chunks := (len(metaKeys) + chunkSize - 1) / chunkSize
	metaCmds := make([]*redis.SliceCmd, 0, chunks)
	lastUsedCmds := make([]*redis.SliceCmd, 0, chunks)
	for start := 0; start < len(metaKeys); start += chunkSize {
		end := start + chunkSize
		if end > len(metaKeys) {
			end = len(metaKeys)
		}
		metaCmds = append(metaCmds, pipe.MGet(ctx, metaKeys[start:end]...))
		lastUsedCmds = append(lastUsedCmds, pipe.MGet(ctx, lastUsedKeys[start:end]...))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, nil, err
	}

	metaOut := make([]any, 0, len(metaKeys))
	for _, cmd := range metaCmds {
		part, err := cmd.Result()
		if err != nil {
			return nil, nil, err
		}
		metaOut = append(metaOut, part...)
	}
	lastUsedOut := make([]any, 0, len(lastUsedKeys))
	for _, cmd := range lastUsedCmds {
		part, err := cmd.Result()
		if err != nil {
			return nil, nil, err
		}
		lastUsedOut = append(lastUsedOut, part...)
	}
	return metaOut, lastUsedOut, nil
}

func buildSchedulerMetadataAccount(account service.Account) service.Account {
	metadata := service.Account{
		ID:                      account.ID,
		Name:                    account.Name,
		Platform:                account.Platform,
		Type:                    account.Type,
		Concurrency:             account.Concurrency,
		LoadFactor:              account.LoadFactor,
		Priority:                account.Priority,
		RateMultiplier:          account.RateMultiplier,
		Status:                  account.Status,
		LastUsedAt:              account.LastUsedAt,
		ExpiresAt:               account.ExpiresAt,
		AutoPauseOnExpired:      account.AutoPauseOnExpired,
		Schedulable:             account.Schedulable,
		RateLimitedAt:           account.RateLimitedAt,
		RateLimitResetAt:        account.RateLimitResetAt,
		OverloadUntil:           account.OverloadUntil,
		TempUnschedulableUntil:  account.TempUnschedulableUntil,
		TempUnschedulableReason: account.TempUnschedulableReason,
		SessionWindowStart:      account.SessionWindowStart,
		SessionWindowEnd:        account.SessionWindowEnd,
		SessionWindowStatus:     account.SessionWindowStatus,
		ParentAccountID:         account.ParentAccountID,
		QuotaDimension:          account.QuotaDimension,
		AccountGroups:           filterSchedulerAccountGroups(account.AccountGroups),
		GroupIDs:                filterSchedulerGroupIDs(account.GroupIDs, account.AccountGroups),
		Credentials:             filterSchedulerCredentials(account.Credentials),
		Extra:                   filterSchedulerExtra(account.Extra),
	}
	// Media admission runs on this projection before full-account hydration.
	// Preserve the live JWT tier precedence without copying tokens to metadata.
	if account.IsGrokOAuth() {
		tier := xai.SubscriptionTierFromJWT(account.GetCredential("access_token"))
		if tier == "" {
			tier = account.GetCredential("subscription_tier")
		}
		if tier != "" {
			if metadata.Credentials == nil {
				metadata.Credentials = make(map[string]any)
			}
			metadata.Credentials["subscription_tier"] = tier
		}
	}
	return metadata
}

func filterSchedulerAccountGroups(accountGroups []service.AccountGroup) []service.AccountGroup {
	if len(accountGroups) == 0 {
		return nil
	}

	filtered := make([]service.AccountGroup, 0, len(accountGroups))
	for _, ag := range accountGroups {
		if ag.GroupID <= 0 {
			continue
		}
		filtered = append(filtered, service.AccountGroup{
			AccountID: ag.AccountID,
			GroupID:   ag.GroupID,
			Priority:  ag.Priority,
			CreatedAt: ag.CreatedAt,
		})
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func filterSchedulerGroupIDs(groupIDs []int64, accountGroups []service.AccountGroup) []int64 {
	if len(groupIDs) == 0 && len(accountGroups) == 0 {
		return nil
	}

	seen := make(map[int64]struct{}, len(groupIDs)+len(accountGroups))
	filtered := make([]int64, 0, len(groupIDs)+len(accountGroups))
	for _, id := range groupIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		filtered = append(filtered, id)
	}
	for _, ag := range accountGroups {
		if ag.GroupID <= 0 {
			continue
		}
		if _, ok := seen[ag.GroupID]; ok {
			continue
		}
		seen[ag.GroupID] = struct{}{}
		filtered = append(filtered, ag.GroupID)
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func filterSchedulerCredentials(credentials map[string]any) map[string]any {
	if len(credentials) == 0 {
		return nil
	}
	// Candidate-list admission evaluates the account override before hydrating
	// the full account. Dropping it silently falls back to the platform threshold.
	//
	// openai_capabilities is consumed by SupportsOpenAIEndpointCapability during
	// candidate admission. Without it, a snapshot-only scheduler applies the
	// capability gate to a projected account whose credentials no longer carry
	// the operator's opt-in, so Seedance/MinMax-H3 accounts are rejected with
	// capability_mismatch while the DB fallback path (full credentials) admits
	// them (#436).
	keys := []string{"model_mapping", "compact_model_mapping", "api_key", "project_id", "oauth_type", "plan_type", "chatgpt_account_id", "account_scheduling_threshold", "base_url", "auth_mode", "openai_auth_mode", "openai_capabilities", "explicit_cache_upstream", "explicit_cache_upstream_max_ttl_seconds"}
	filtered := make(map[string]any)
	for _, key := range keys {
		if value, ok := credentials[key]; ok && value != nil {
			filtered[key] = value
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func filterSchedulerExtra(extra map[string]any) map[string]any {
	if len(extra) == 0 {
		return nil
	}
	keys := []string{
		// Anthropic shared-window and Fable-only threshold checks run on this
		// projection. UpdateExtra refreshes both payloads without a bucket rebuild.
		"session_window_utilization",
		"passive_usage_7d_utilization",
		"passive_usage_7d_reset",
		"passive_usage_7d_oi_utilization",
		"passive_usage_7d_oi_reset",
		"quota_limit",
		"quota_used",
		"quota_daily_limit",
		"quota_daily_used",
		"quota_daily_start",
		"quota_daily_reset_mode",
		"quota_daily_reset_hour",
		"quota_weekly_limit",
		"quota_weekly_used",
		"quota_weekly_start",
		"quota_weekly_reset_mode",
		"quota_weekly_reset_day",
		"quota_weekly_reset_hour",
		"quota_reset_timezone",
		"mixed_scheduling",
		"window_cost_limit",
		"window_cost_sticky_reserve",
		// Candidate RPM checks consume this projection before full hydration.
		"base_rpm",
		"rpm_strategy",
		"rpm_sticky_buffer",
		"max_sessions",
		"session_idle_timeout_minutes",
		"openai_oauth_responses_websockets_v2_enabled",
		"openai_oauth_responses_websockets_v2_mode",
		"openai_apikey_responses_websockets_v2_enabled",
		"openai_apikey_responses_websockets_v2_mode",
		"responses_websockets_v2_enabled",
		"openai_ws_enabled",
		"openai_ws_force_http",
		"openai_responses_mode",
		"openai_responses_supported",
		service.OpenAIMultimodalModeExtraKey,
		service.OpenAIMultimodalSupportedExtraKey,
		// Passthrough accounts intentionally accept models outside the cached
		// model_mapping whitelist. These flags are consumed during scheduling,
		// so omitting them makes a valid account look unsupported after a snapshot
		// round-trip even though forwarding still treats it as passthrough.
		"openai_passthrough",
		"openai_passthrough_model_filter",
		// 生图尺寸档位在候选过滤阶段按本投影判定，裁掉后受限账号会接到不允许的档位。
		service.AccountExtraOpenAIImageSizeTiers,
		"openai_copilot_sdk",
		service.CodexVideoReadBridgeExtraKey,
		service.CodexVideoReadBridgeLegacyExtraKey,
		service.OpenAIVideoReadBridgeModeExtraKey,
		"excel_bps_enabled",
		"excel_bps_models",
		"openai_oauth_passthrough",
		service.CodexRequestCompressionExtraKey,
		"codex_fingerprint_mode",
		"codex_fingerprint_seed",
		"codex_5h_used_percent",
		"codex_7d_used_percent",
		"codex_5h_reset_at",
		"codex_7d_reset_at",
		"codex_5h_reset_after_seconds",
		"codex_7d_reset_after_seconds",
		"codex_usage_updated_at",
		"auto_pause_5h_threshold",
		"auto_pause_7d_threshold",
		"auto_pause_5h_disabled",
		"auto_pause_7d_disabled",
		service.OpenAIAutoResetCreditEnabledExtraKey,
		service.OpenAIAutoResetCredit5hThresholdExtraKey,
		service.OpenAIAutoResetCredit7dThresholdExtraKey,
		service.OpenAIAutoResetCredit5hDisabledExtraKey,
		service.OpenAIAutoResetCredit7dDisabledExtraKey,
		service.OpenAIAutoResetCreditExpiryEnabledExtraKey,
		service.OpenAIAutoResetCreditExpiryMinutesExtraKey,
		service.OpenAIAutoResetCreditStateExtraKey,
		"model_rate_limits",
		service.UpstreamBillingProbeExtraKey,
		service.GrokMediaEligibleExtraKey,
		"grok_billing_snapshot",
	}
	filtered := make(map[string]any)
	for _, key := range keys {
		if value, ok := extra[key]; ok && value != nil {
			if key == service.UpstreamBillingProbeExtraKey {
				filteredProbe := filterSchedulerUpstreamBillingProbe(value)
				if filteredProbe == nil {
					continue
				}
				value = filteredProbe
			}
			filtered[key] = value
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func filterSchedulerUpstreamBillingProbe(value any) map[string]any {
	source, ok := value.(map[string]any)
	if !ok {
		return nil
	}

	status, ok := source["status"].(string)
	if !ok || status == "" {
		return nil
	}
	filtered := map[string]any{"status": status}
	for _, key := range []string{"received_at", "fresh_until", "next_probe_at"} {
		if field, exists := source[key]; exists && field != nil {
			filtered[key] = field
		}
	}
	data, ok := source["data"].(map[string]any)
	if !ok {
		return filtered
	}
	filteredData := make(map[string]any)
	for _, key := range []string{
		"billing_scope",
		"resolved_rate_multiplier",
		"peak_rate_enabled",
		"peak_start",
		"peak_end",
		"peak_rate_multiplier",
		"timezone",
	} {
		if field, exists := data[key]; exists && field != nil {
			filteredData[key] = field
		}
	}
	if len(filteredData) > 0 {
		filtered["data"] = filteredData
	}
	return filtered
}
