package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const stickySessionPrefix = "sticky_session:"
const openAIResponsesSessionWindowPrefix = "openai_responses_session_window:"
const liveCallPrefix = "live:call:"

type cyberSessionScopeCacheEntry struct {
	key       string
	expiresAt time.Time
}

type gatewayCache struct {
	rdb *redis.Client

	scopeCacheMu  sync.RWMutex
	scopeCacheGen uint64
	scopeCache    map[string]cyberSessionScopeCacheEntry
	nowFunc       func() time.Time
}

func NewGatewayCache(rdb *redis.Client) service.GatewayCache {
	return &gatewayCache{
		rdb:        rdb,
		scopeCache: make(map[string]cyberSessionScopeCacheEntry),
	}
}

// buildSessionKey 构建 session key，包含 groupID 实现分组隔离
// 格式: sticky_session:{groupID}:{sessionHash}
func buildSessionKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", stickySessionPrefix, groupID, sessionHash)
}

func buildOpenAIResponsesSessionWindowKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", openAIResponsesSessionWindowPrefix, groupID, sessionHash)
}

func (c *gatewayCache) GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error) {
	key := buildSessionKey(groupID, sessionHash)
	accountID, err := c.rdb.Get(ctx, key).Int64()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, service.ErrStickySessionNotFound
		}
		return 0, err
	}
	return accountID, nil
}

func (c *gatewayCache) SetSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) error {
	key := buildSessionKey(groupID, sessionHash)
	return setHealthySessionScript.Run(ctx, c.rdb, []string{key, fmt.Sprintf("%s:failed:%d", key, accountID)}, accountID, ttl.Milliseconds()).Err()
}

// buildBlockedSessionKey keeps blocked sessions in their own namespace so a
// block can never be mistaken for a sticky-account binding (and vice versa).
func buildBlockedSessionKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("blocked:sess:%d:%s", groupID, sessionHash)
}

// BlockSession marks a conversation as blocked; later requests are rejected
// without touching an upstream.
func (c *gatewayCache) BlockSession(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	if sessionHash == "" {
		return nil
	}
	return c.rdb.Set(ctx, buildBlockedSessionKey(groupID, sessionHash), "1", ttl).Err()
}

// IsSessionBlocked reports whether the conversation is still blocked.
func (c *gatewayCache) IsSessionBlocked(ctx context.Context, groupID int64, sessionHash string) (bool, error) {
	if sessionHash == "" {
		return false, nil
	}
	n, err := c.rdb.Exists(ctx, buildBlockedSessionKey(groupID, sessionHash)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

var setHealthySessionScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return 1
`)

var invalidateFailedSessionScript = redis.NewScript(`
if ARGV[4] == '1' then
  redis.call('SET', KEYS[2], '1', 'EX', 60)
  if redis.call('GET', KEYS[1]) == ARGV[1] then redis.call('DEL', KEYS[1]) end
end
if ARGV[5] == '1' then
  redis.call('ZREMRANGEBYSCORE', KEYS[3], '-inf', ARGV[2])
  redis.call('ZADD', KEYS[3], ARGV[3], ARGV[1])
  redis.call('EXPIRE', KEYS[3], 60)
end
return 1
`)

func (c *gatewayCache) InvalidateFailedSession(ctx context.Context, groupID, userID int64, sessionHash string, accountID int64) error {
	key := buildSessionKey(groupID, sessionHash)
	now := time.Now().Unix()
	hasSession, hasUser := 0, 0
	if sessionHash != "" {
		hasSession = 1
	}
	if userID > 0 {
		hasUser = 1
	}
	return invalidateFailedSessionScript.Run(ctx, c.rdb, []string{key, fmt.Sprintf("%s:failed:%d", key, accountID), fmt.Sprintf("upstream_failed_user:%d:%d", groupID, userID)}, accountID, now, now+60, hasSession, hasUser).Err()
}

func (c *gatewayCache) FailedUserAccounts(ctx context.Context, groupID, userID int64) ([]int64, error) {
	values, err := c.rdb.ZRangeArgs(ctx, redis.ZRangeArgs{Key: fmt.Sprintf("upstream_failed_user:%d:%d", groupID, userID), Start: fmt.Sprintf("(%d", time.Now().Unix()), Stop: "+inf", ByScore: true}).Result()
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(values))
	for _, value := range values {
		if id, err := strconv.ParseInt(value, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (c *gatewayCache) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	key := buildSessionKey(groupID, sessionHash)
	return c.rdb.Expire(ctx, key, ttl).Err()
}

// DeleteSessionAccountID 删除粘性会话与账号的绑定关系。
// 当检测到绑定的账号不可用（如状态错误、禁用、不可调度等）时调用，
// 以便下次请求能够重新选择可用账号。
//
// DeleteSessionAccountID removes the sticky session binding for the given session.
// Called when the bound account becomes unavailable (e.g., error status, disabled,
// or unschedulable), allowing subsequent requests to select a new available account.
func (c *gatewayCache) DeleteSessionAccountID(ctx context.Context, groupID int64, sessionHash string) error {
	key := buildSessionKey(groupID, sessionHash)
	return c.rdb.Del(ctx, key).Err()
}

// routeGroupPrefix namespaces the smart-routing group bindings away from the
// account-level sticky sessions above.
const routeGroupPrefix = "route_group:"

// buildRouteGroupKey names the binding of one conversation to one of an API key's
// groups: route_group:{apiKeyID}:{model}:{session}. The model and the session hash
// are digested so the key stays short and safe whatever the client sent.
func buildRouteGroupKey(apiKeyID int64, model, sessionHash string) string {
	m := sha256.Sum256([]byte(model))
	h := sha256.Sum256([]byte(sessionHash))
	return fmt.Sprintf("%s%d:%s:%s", routeGroupPrefix, apiKeyID, hex.EncodeToString(m[:6]), hex.EncodeToString(h[:12]))
}

var _ service.RouteGroupBindingCache = (*gatewayCache)(nil)

// GetRouteGroup returns the group a session is bound to, or ErrStickySessionNotFound.
func (c *gatewayCache) GetRouteGroup(ctx context.Context, apiKeyID int64, model, sessionHash string) (int64, error) {
	groupID, err := c.rdb.Get(ctx, buildRouteGroupKey(apiKeyID, model, sessionHash)).Int64()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, service.ErrStickySessionNotFound
		}
		return 0, err
	}
	return groupID, nil
}

// SetRouteGroup binds (or re-binds) a session to a group and restarts its lifetime.
func (c *gatewayCache) SetRouteGroup(ctx context.Context, apiKeyID int64, model, sessionHash string, groupID int64, ttl time.Duration) error {
	return c.rdb.Set(ctx, buildRouteGroupKey(apiKeyID, model, sessionHash), groupID, ttl).Err()
}

var claimOpenAIResponsesSessionWindowScript = redis.NewScript(`
local previous = redis.call('GET', KEYS[1])
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return previous
`)

var compareAndRefreshOpenAIResponsesSessionWindowScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if current == false or current ~= ARGV[1] then
  return 0
end
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return 1
`)

var compareAndDeleteOpenAIResponsesSessionWindowScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if current == false or current ~= ARGV[1] then
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`)

func (c *gatewayCache) ClaimOpenAIResponsesSessionWindow(ctx context.Context, groupID int64, sessionHash string, owner []byte, ttl time.Duration) ([]byte, error) {
	if c == nil || c.rdb == nil {
		return nil, errors.New("gateway cache unavailable")
	}
	if len(owner) == 0 || strings.TrimSpace(sessionHash) == "" || ttl <= 0 {
		return nil, errors.New("invalid OpenAI Responses session-window claim")
	}
	result, err := claimOpenAIResponsesSessionWindowScript.Run(
		ctx,
		c.rdb,
		[]string{buildOpenAIResponsesSessionWindowKey(groupID, sessionHash)},
		owner,
		ttl.Milliseconds(),
	).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch value := result.(type) {
	case nil:
		return nil, nil
	case string:
		return []byte(value), nil
	case []byte:
		return append([]byte(nil), value...), nil
	default:
		return nil, fmt.Errorf("unexpected OpenAI Responses session-window claim result %T", result)
	}
}

func (c *gatewayCache) CompareAndRefreshOpenAIResponsesSessionWindow(ctx context.Context, groupID int64, sessionHash string, expected []byte, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, errors.New("gateway cache unavailable")
	}
	if len(expected) == 0 || strings.TrimSpace(sessionHash) == "" || ttl <= 0 {
		return false, errors.New("invalid OpenAI Responses session-window refresh")
	}
	n, err := compareAndRefreshOpenAIResponsesSessionWindowScript.Run(
		ctx,
		c.rdb,
		[]string{buildOpenAIResponsesSessionWindowKey(groupID, sessionHash)},
		expected,
		ttl.Milliseconds(),
	).Int()
	return n == 1, err
}

func (c *gatewayCache) CompareAndDeleteOpenAIResponsesSessionWindow(ctx context.Context, groupID int64, sessionHash string, expected []byte) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, errors.New("gateway cache unavailable")
	}
	if len(expected) == 0 || strings.TrimSpace(sessionHash) == "" {
		return false, errors.New("invalid OpenAI Responses session-window delete")
	}
	n, err := compareAndDeleteOpenAIResponsesSessionWindowScript.Run(
		ctx,
		c.rdb,
		[]string{buildOpenAIResponsesSessionWindowKey(groupID, sessionHash)},
		expected,
	).Int()
	return n == 1, err
}

var _ service.OpenAIWSSessionPreemptionCache = (*gatewayCache)(nil)

const (
	grokVideoPendingBillingPrefix = "grok_video_pending:"
	grokVideoBilledPrefix         = "grok_video_billed:"
)

func (c *gatewayCache) SetGrokVideoPendingBilling(ctx context.Context, key string, payload []byte, ttl time.Duration) error {
	if c == nil || c.rdb == nil {
		return errors.New("gateway cache unavailable")
	}
	key = strings.TrimSpace(key)
	if key == "" || len(payload) == 0 {
		return errors.New("invalid grok video pending billing payload")
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return c.rdb.Set(ctx, grokVideoPendingBillingPrefix+key, payload, ttl).Err()
}

func (c *gatewayCache) GetGrokVideoPendingBilling(ctx context.Context, key string) ([]byte, error) {
	if c == nil || c.rdb == nil {
		return nil, errors.New("gateway cache unavailable")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("invalid grok video pending billing key")
	}
	val, err := c.rdb.Get(ctx, grokVideoPendingBillingPrefix+key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	return val, nil
}

func (c *gatewayCache) ClaimGrokVideoBilled(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, errors.New("gateway cache unavailable")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return false, errors.New("invalid grok video billed key")
	}
	if ttl <= 0 {
		ttl = 48 * time.Hour
	}
	return c.rdb.SetNX(ctx, grokVideoBilledPrefix+key, "1", ttl).Result()
}

func (c *gatewayCache) ReleaseGrokVideoBilled(ctx context.Context, key string) error {
	if c == nil || c.rdb == nil {
		return errors.New("gateway cache unavailable")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("invalid grok video billed key")
	}
	return c.rdb.Del(ctx, grokVideoBilledPrefix+key).Err()
}

// Compile-time assertion: gatewayCache must implement CyberSessionBlockStore
// and its optional first-turn indexing extension.
var _ service.CyberSessionBlockStore = (*gatewayCache)(nil)
var _ service.CyberSessionFirstTurnBlockStore = (*gatewayCache)(nil)
var _ service.LiveCallStore = (*gatewayCache)(nil)

const reasoningContentPrefix = "reasoning_content:"

// reasoningContentDefaultTTL 是 reasoning 缓存的默认过期时间（调用方传入非正 TTL 时兜底）。
// 从 7 天缩至 48 小时，防止 Redis 中 reasoning_content:* 长期堆积占满内存/Swap；
// 当前未暴露独立配置项，如需调整直接修改此常量。
const reasoningContentDefaultTTL = 48 * time.Hour

// SetReasoningContent 按 reasoning item id 缓存 reasoning 全文。
// itemID 或 content 为空时直接返回 nil（无可缓存内容，属正常情况而非错误）。
// 大值会被透明 gzip 压缩后再存（见 gateway_cache_reasoning_codec.go），对调用方不可见。
func (c *gatewayCache) SetReasoningContent(ctx context.Context, itemID string, content string, ttl time.Duration) error {
	if c == nil || c.rdb == nil {
		return errors.New("gateway cache unavailable")
	}
	itemID = strings.TrimSpace(itemID)
	if itemID == "" || content == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = reasoningContentDefaultTTL
	}
	return c.rdb.Set(ctx, reasoningContentPrefix+itemID, encodeReasoningContent(itemID, content), ttl).Err()
}

// GetReasoningContent 返回缓存的 reasoning 全文（压缩值会被还原，与写入时逐字节相同）；
// 未命中返回 service.ErrReasoningContentNotFound。压缩流损坏或解压超限也按未命中处理，
// 调用方对未命中本来就是降级，不能因此多出一类错误。
func (c *gatewayCache) GetReasoningContent(ctx context.Context, itemID string) (string, error) {
	if c == nil || c.rdb == nil {
		return "", errors.New("gateway cache unavailable")
	}
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return "", service.ErrReasoningContentNotFound
	}
	val, err := c.rdb.Get(ctx, reasoningContentPrefix+itemID).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", service.ErrReasoningContentNotFound
		}
		return "", err
	}
	content, ok := decodeReasoningContent(val)
	if !ok {
		return "", service.ErrReasoningContentNotFound
	}
	return content, nil
}

const (
	cyberSessionBlockPrefix          = "cyber_session_block:"
	cyberSessionScopePrefix          = "cyber_session_scope:"
	cyberSessionRedisCommandMaxKeys  = 128
	cyberSessionScopeValueLegacy     = "1"
	cyberSessionScopeV2Prefix        = "v2\n"
	cyberSessionFirstTurnsMaxEntries = 64
	cyberSessionExactKeysMaxEntries  = 256
	cyberSessionScopeCacheTTL        = 5 * time.Second
	cyberSessionScopeCacheMaxEntries = 4096
)

// setCyberSessionScopeWithFirstTurnScript atomically stores both first-turn
// fingerprints and exact block keys inside the single scope key ("v2\n...")
// so there is no split write and evicting the scope key can never leave
// orphaned exact blocks hidden behind a recreated complete set.
//
// Rolling-upgrade & overflow safety:
//   - If an older node (v2.4.11) or legacy write already set scope="1", stay in
//     legacy mode ("1") and write the new exact block keys atomically.
//   - If firstTurnFP is empty, any input contains wire delimiters (\n or \t),
//     the scope value is an unrecognized non-v2 format, or adding the entry
//     would exceed maxFirstTurns/maxExactKeys, atomically migrate any existing
//     v2 exact keys plus the new keys to cyber_session_block:<k> and downgrade
//     scope to "1".
var setCyberSessionScopeWithFirstTurnScript = redis.NewScript(`
local scopeKey = KEYS[1]
local fp = ARGV[1]
local ttlMs = tonumber(ARGV[2]) or 0
local maxFirstTurns = tonumber(ARGV[3]) or 64
local maxExactKeys = tonumber(ARGV[4]) or 256
local blockPrefix = ARGV[5]

local function setWithTTL(k, v, ms)
	if ms and ms > 0 then
		redis.call('SET', k, v, 'PX', ms)
	else
		redis.call('SET', k, v)
	end
end

local function hasDelim(s)
	return string.find(s, '[\n\t\r]') ~= nil
end

local function parseV2(raw)
	if not raw or string.sub(raw, 1, 3) ~= 'v2\n' then
		return nil, nil, false
	end
	local fps = {}
	local fpList = {}
	local keys = {}
	local keyList = {}
	local rest = string.sub(raw, 4)
	for line in string.gmatch(rest, '[^\n]+') do
		local tag = string.sub(line, 1, 2)
		if tag == 'f\t' then
			for item in string.gmatch(string.sub(line, 3), '[^\t]+') do
				if not fps[item] then
					fps[item] = true
					fpList[#fpList + 1] = item
				end
			end
		elseif tag == 'k\t' then
			for item in string.gmatch(string.sub(line, 3), '[^\t]+') do
				if not keys[item] then
					keys[item] = true
					keyList[#keyList + 1] = item
				end
			end
		end
	end
	if #fpList == 0 or #keyList == 0 then
		return nil, nil, false
	end
	return { set = fps, list = fpList }, { set = keys, list = keyList }, true
end

local newKeys = {}
local newKeySet = {}
local badInput = (fp == '' or hasDelim(fp))
for i = 6, #ARGV do
	local k = ARGV[i]
	if k and k ~= '' then
		if hasDelim(k) then
			badInput = true
		end
		if not newKeySet[k] then
			newKeySet[k] = true
			newKeys[#newKeys + 1] = k
		end
	end
end
if #newKeys == 0 then
	return 0
end

local cur = redis.call('GET', scopeKey)
local curPTTL = -2
if cur ~= false then
	curPTTL = redis.call('PTTL', scopeKey)
end

local function effectiveMigrateTTL()
	if ttlMs <= 0 or curPTTL == -1 then
		return 0
	end
	if curPTTL > ttlMs then
		return curPTTL
	end
	return ttlMs
end

local function downgradeLegacy(existingKeys)
	if existingKeys then
		local migTTL = effectiveMigrateTTL()
		for i = 1, #existingKeys do
			setWithTTL(blockPrefix .. existingKeys[i], '1', migTTL)
		end
	end
	for i = 1, #newKeys do
		setWithTTL(blockPrefix .. newKeys[i], '1', ttlMs)
	end
	setWithTTL(scopeKey, '1', effectiveMigrateTTL())
	return 1
end

if cur == '1' then
	return downgradeLegacy(nil)
end

local fpState, keyState, isV2 = parseV2(cur)
if cur ~= false and not isV2 then
	return downgradeLegacy(nil)
end

if badInput then
	if isV2 then
		return downgradeLegacy(keyState.list)
	end
	return downgradeLegacy(nil)
end

if not isV2 then
	fpState = { set = {}, list = {} }
	keyState = { set = {}, list = {} }
end

local addedFPs = 0
if not fpState.set[fp] then
	addedFPs = 1
end
local addedKeys = 0
for i = 1, #newKeys do
	if not keyState.set[newKeys[i]] then
		addedKeys = addedKeys + 1
	end
end

if (#fpState.list + addedFPs) > maxFirstTurns or (#keyState.list + addedKeys) > maxExactKeys then
	return downgradeLegacy(keyState.list)
end

if not fpState.set[fp] then
	fpState.set[fp] = true
	fpState.list[#fpState.list + 1] = fp
end
for i = 1, #newKeys do
	local k = newKeys[i]
	if not keyState.set[k] then
		keyState.set[k] = true
		keyState.list[#keyState.list + 1] = k
	end
end

local encoded = 'v2\nf\t' .. table.concat(fpState.list, '\t') .. '\nk\t' .. table.concat(keyState.list, '\t')
setWithTTL(scopeKey, encoded, ttlMs)
return 2
`)

// setCyberSessionScopeLegacyScript downgrades a scope to legacy mode ("1")
// while preserving any inline v2 exact block keys by migrating them to
// cyber_session_block:<k> atomically.
var setCyberSessionScopeLegacyScript = redis.NewScript(`
local scopeKey = KEYS[1]
local ttlMs = tonumber(ARGV[1]) or 0
local blockPrefix = ARGV[2]

local function setWithTTL(k, v, ms)
	if ms and ms > 0 then
		redis.call('SET', k, v, 'PX', ms)
	else
		redis.call('SET', k, v)
	end
end

local cur = redis.call('GET', scopeKey)
local curPTTL = -2
if cur ~= false then
	curPTTL = redis.call('PTTL', scopeKey)
end
local scopeTTL = ttlMs
if ttlMs <= 0 or curPTTL == -1 then
	scopeTTL = 0
elseif curPTTL > ttlMs then
	scopeTTL = curPTTL
end

if cur and string.sub(cur, 1, 3) == 'v2\n' then
	local rest = string.sub(cur, 4)
	for line in string.gmatch(rest, '[^\n]+') do
		if string.sub(line, 1, 2) == 'k\t' then
			for item in string.gmatch(string.sub(line, 3), '[^\t]+') do
				setWithTTL(blockPrefix .. item, '1', scopeTTL)
			end
		end
	end
end

setWithTTL(scopeKey, '1', scopeTTL)
return 1
`)

func decodeCyberSessionScopeV2(raw string) (map[string]struct{}, map[string]struct{}, bool) {
	if !strings.HasPrefix(raw, cyberSessionScopeV2Prefix) {
		return nil, nil, false
	}
	var fps, exactKeys map[string]struct{}
	rest := raw[len(cyberSessionScopeV2Prefix):]
	for rest != "" {
		var line string
		if idx := strings.IndexByte(rest, '\n'); idx >= 0 {
			line = rest[:idx]
			rest = rest[idx+1:]
		} else {
			line = rest
			rest = ""
		}
		if payload, ok := strings.CutPrefix(line, "f\t"); ok {
			parts := strings.Split(payload, "\t")
			if fps == nil {
				fps = make(map[string]struct{}, len(parts))
			}
			for _, p := range parts {
				if p != "" {
					fps[strings.Clone(p)] = struct{}{}
				}
			}
		} else if payload, ok := strings.CutPrefix(line, "k\t"); ok {
			parts := strings.Split(payload, "\t")
			if exactKeys == nil {
				exactKeys = make(map[string]struct{}, len(parts))
			}
			for _, p := range parts {
				if p != "" {
					exactKeys[strings.Clone(p)] = struct{}{}
				}
			}
		}
	}
	if len(fps) == 0 || len(exactKeys) == 0 {
		return nil, nil, false
	}
	return fps, exactKeys, true
}

func (c *gatewayCache) now() time.Time {
	if c != nil && c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

func (c *gatewayCache) invalidateCyberSessionScopeCache(scopeKey string) {
	if c == nil || scopeKey == "" {
		return
	}
	c.scopeCacheMu.Lock()
	c.scopeCacheGen++
	delete(c.scopeCache, scopeKey)
	c.scopeCacheMu.Unlock()
}

func (c *gatewayCache) loadCyberSessionScopeNegativeCache(scopeKey string, now time.Time) (uint64, bool) {
	c.scopeCacheMu.RLock()
	gen := c.scopeCacheGen
	entry, ok := c.scopeCache[scopeKey]
	c.scopeCacheMu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return gen, false
	}
	return gen, true
}

func (c *gatewayCache) storeCyberSessionScopeNegativeCache(scopeKey string, expectedGen uint64, now time.Time) {
	c.scopeCacheMu.Lock()
	defer c.scopeCacheMu.Unlock()
	if c.scopeCacheGen != expectedGen {
		return
	}
	if c.scopeCache == nil {
		c.scopeCache = make(map[string]cyberSessionScopeCacheEntry)
	}
	if existing, ok := c.scopeCache[scopeKey]; ok {
		// Reuse detached key stored in entry so mapassign never pins a caller's backing string.
		c.scopeCache[existing.key] = cyberSessionScopeCacheEntry{
			key:       existing.key,
			expiresAt: now.Add(cyberSessionScopeCacheTTL),
		}
		return
	}
	if len(c.scopeCache) >= cyberSessionScopeCacheMaxEntries {
		for k, v := range c.scopeCache {
			if !now.Before(v.expiresAt) {
				delete(c.scopeCache, k)
			}
		}
		if len(c.scopeCache) >= cyberSessionScopeCacheMaxEntries {
			// Evict a quarter of entries when still full under extreme churn.
			toEvict := cyberSessionScopeCacheMaxEntries / 4
			for k := range c.scopeCache {
				delete(c.scopeCache, k)
				toEvict--
				if toEvict <= 0 {
					break
				}
			}
		}
	}
	clonedKey := strings.Clone(scopeKey)
	c.scopeCache[clonedKey] = cyberSessionScopeCacheEntry{
		key:       clonedKey,
		expiresAt: now.Add(cyberSessionScopeCacheTTL),
	}
}

func cyberSessionTTLMs(ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}
	ms := ttl.Milliseconds()
	if ms == 0 {
		return 1
	}
	return ms
}

func (c *gatewayCache) writeCyberSessionBlockKeys(ctx context.Context, keys []string, ttl time.Duration) error {
	exactKeys := make([]string, 0, cyberSessionRedisCommandMaxKeys)
	flush := func() error {
		if len(exactKeys) == 0 {
			return nil
		}
		pipe := c.rdb.TxPipeline()
		for _, key := range exactKeys {
			pipe.Set(ctx, cyberSessionBlockPrefix+key, "1", ttl)
		}
		_, err := pipe.Exec(ctx)
		exactKeys = exactKeys[:0]
		return err
	}
	for _, key := range keys {
		if key != "" {
			exactKeys = append(exactKeys, key)
			if len(exactKeys) == cyberSessionRedisCommandMaxKeys {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}

// SetCyberSessionBlocked writes exact blocks in bounded transactions. The
// coarse scope is activated (migrating any inline v2 exact blocks first) only
// after all exact blocks have been stored.
func (c *gatewayCache) SetCyberSessionBlocked(ctx context.Context, scopeKey string, keys []string, ttl time.Duration) error {
	if len(keys) == 0 {
		return nil
	}
	if err := c.writeCyberSessionBlockKeys(ctx, keys, ttl); err != nil {
		return err
	}
	if scopeKey != "" {
		defer c.invalidateCyberSessionScopeCache(scopeKey)
		return setCyberSessionScopeLegacyScript.Run(
			ctx,
			c.rdb,
			[]string{cyberSessionScopePrefix + scopeKey},
			cyberSessionTTLMs(ttl),
			cyberSessionBlockPrefix,
		).Err()
	}
	return nil
}

// SetCyberSessionBlockedWithFirstTurn atomically publishes the refusal's exact
// block keys and first-turn fingerprint in a single Redis Lua call (storing
// both inline inside cyber_session_scope:<scope> in v2 format, or migrating to
// legacy mode on overflow/empty-fp/legacy-scope) and invalidates the local
// negative cache.
func (c *gatewayCache) SetCyberSessionBlockedWithFirstTurn(ctx context.Context, scopeKey string, keys []string, firstTurnFP string, ttl time.Duration) error {
	cleanKeys := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != "" {
			cleanKeys = append(cleanKeys, k)
		}
	}
	if len(cleanKeys) == 0 {
		return nil
	}
	if scopeKey == "" || len(cleanKeys) > cyberSessionRedisCommandMaxKeys {
		return c.SetCyberSessionBlocked(ctx, scopeKey, cleanKeys, ttl)
	}
	defer c.invalidateCyberSessionScopeCache(scopeKey)
	args := make([]any, 0, 5+len(cleanKeys))
	args = append(args,
		firstTurnFP,
		cyberSessionTTLMs(ttl),
		cyberSessionFirstTurnsMaxEntries,
		cyberSessionExactKeysMaxEntries,
		cyberSessionBlockPrefix,
	)
	for _, k := range cleanKeys {
		args = append(args, k)
	}
	return setCyberSessionScopeWithFirstTurnScript.Run(
		ctx,
		c.rdb,
		[]string{cyberSessionScopePrefix + scopeKey},
		args...,
	).Err()
}

func (c *gatewayCache) GetCyberSessionScopeState(ctx context.Context, scopeKey string) (service.CyberSessionScopeState, error) {
	if c == nil || c.rdb == nil {
		return service.CyberSessionScopeState{}, errors.New("gateway cache unavailable")
	}
	if scopeKey == "" {
		return service.CyberSessionScopeState{}, nil
	}
	now := c.now()
	gen, cachedInactive := c.loadCyberSessionScopeNegativeCache(scopeKey, now)
	if cachedInactive {
		return service.CyberSessionScopeState{Active: false}, nil
	}
	val, err := c.rdb.Get(ctx, cyberSessionScopePrefix+scopeKey).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			c.storeCyberSessionScopeNegativeCache(scopeKey, gen, now)
			return service.CyberSessionScopeState{Active: false}, nil
		}
		return service.CyberSessionScopeState{}, err
	}
	if fps, exactKeys, ok := decodeCyberSessionScopeV2(val); ok {
		return service.CyberSessionScopeState{
			Active:                  true,
			HasCompleteFirstTurnSet: true,
			FirstTurns:              fps,
			ExactKeys:               exactKeys,
		}, nil
	}
	return service.CyberSessionScopeState{Active: true}, nil
}

func (c *gatewayCache) IsCyberSessionScopeActive(ctx context.Context, scopeKey string) (bool, error) {
	state, err := c.GetCyberSessionScopeState(ctx, scopeKey)
	if err != nil {
		return false, err
	}
	return state.Active, nil
}

// FindCyberSessionBlocked checks bounded batches in caller order and stops at
// the first blocked key, preserving the original earliest-match behavior.
func (c *gatewayCache) FindCyberSessionBlocked(ctx context.Context, keys []string) (string, error) {
	if len(keys) == 0 {
		return "", nil
	}
	for start := 0; start < len(keys); start += cyberSessionRedisCommandMaxKeys {
		end := start + cyberSessionRedisCommandMaxKeys
		if end > len(keys) {
			end = len(keys)
		}
		redisKeys := make([]string, end-start)
		for i, key := range keys[start:end] {
			redisKeys[i] = cyberSessionBlockPrefix + key
		}
		values, err := c.rdb.MGet(ctx, redisKeys...).Result()
		if err != nil {
			return "", err
		}
		for i, value := range values {
			if value != nil {
				return keys[start+i], nil
			}
		}
	}
	return "", nil
}

var claimLiveControllerScript = redis.NewScript(`
	local key = KEYS[1]
	local target = ARGV[1]
	local owner = ARGV[2]
	local current = redis.call('HGET', key, 'controller')
	if current == false or current == 'closed' then
		return 0
	end
	if target == 'observer' and current ~= 'pending' then
		return 0
	end
	if target == 'proxy' and current ~= 'pending' and current ~= 'observer' and
		(current ~= 'proxy' or redis.call('HGET', key, 'controller_owner') ~= owner) then
		return 0
	end
	redis.call('HSET', key, 'controller', target, 'controller_owner', owner)
	return 1
`)

var markLiveCallClosedScript = redis.NewScript(`
	local key = KEYS[1]
	if redis.call('EXISTS', key) == 0 then
		return 0
	end
	if redis.call('HGET', key, 'controller') == 'closed' then
		return 0
	end
	redis.call('HSET', key, 'controller', 'closed', 'controller_owner', '')
	redis.call('EXPIRE', key, ARGV[1])
	return 1
`)

var releaseLiveControllerScript = redis.NewScript(`
	local key = KEYS[1]
	if redis.call('HGET', key, 'controller') ~= 'proxy' or
		redis.call('HGET', key, 'controller_owner') ~= ARGV[1] then
		return 0
	end
	redis.call('HSET', key, 'controller', 'pending', 'controller_owner', '')
	return 1
`)

func liveCallKey(callHash string) string {
	return liveCallPrefix + callHash
}

func HashLiveCallID(callID string) string {
	sum := sha256.Sum256([]byte(callID))
	return hex.EncodeToString(sum[:])
}

func (c *gatewayCache) SaveLiveCall(ctx context.Context, record *service.LiveCallRecord, ttl time.Duration) error {
	if record == nil || record.CallHash == "" || record.CallID == "" {
		return fmt.Errorf("invalid live call record")
	}
	values := map[string]any{
		"call_id":                 record.CallID,
		"account_id":              record.AccountID,
		"api_key_id":              record.APIKeyID,
		"user_id":                 record.UserID,
		"group_id":                record.GroupID,
		"subscription_id":         record.SubscriptionID,
		"lease_id":                record.LeaseID,
		"model":                   record.Model,
		"requested_model":         record.RequestedModel,
		"session_requested_model": record.SessionRequestedModel,
		"return_requested_model":  strconv.FormatBool(record.ReturnRequestedModel),
		"created_at":              record.CreatedAt.UnixMilli(),
		"expires_at":              record.ExpiresAt.UnixMilli(),
		"controller":              record.Controller,
		"controller_owner":        record.ControllerOwner,
		"user_agent":              record.UserAgent,
		"ip_address":              record.IPAddress,
		"inbound_endpoint":        record.InboundEndpoint,
		"attestation":             record.AttestationCiphertext,
	}
	key := liveCallKey(record.CallHash)
	pipe := c.rdb.TxPipeline()
	pipe.HSet(ctx, key, values)
	pipe.Expire(ctx, key, ttl)
	_, err := pipe.Exec(ctx)
	return err
}

func (c *gatewayCache) GetLiveCall(ctx context.Context, callHash string) (*service.LiveCallRecord, error) {
	values, err := c.rdb.HGetAll(ctx, liveCallKey(callHash)).Result()
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, service.ErrLiveCallNotFound
	}
	parseInt := func(field string) int64 {
		value, _ := strconv.ParseInt(values[field], 10, 64)
		return value
	}
	createdAt := time.UnixMilli(parseInt("created_at"))
	expiresAt := time.UnixMilli(parseInt("expires_at"))
	return &service.LiveCallRecord{
		CallID:                values["call_id"],
		CallHash:              callHash,
		AccountID:             parseInt("account_id"),
		APIKeyID:              parseInt("api_key_id"),
		UserID:                parseInt("user_id"),
		GroupID:               parseInt("group_id"),
		SubscriptionID:        parseInt("subscription_id"),
		LeaseID:               values["lease_id"],
		Model:                 values["model"],
		RequestedModel:        values["requested_model"],
		SessionRequestedModel: values["session_requested_model"],
		ReturnRequestedModel:  values["return_requested_model"] == "true",
		CreatedAt:             createdAt,
		ExpiresAt:             expiresAt,
		Controller:            values["controller"],
		ControllerOwner:       values["controller_owner"],
		UserAgent:             values["user_agent"],
		IPAddress:             values["ip_address"],
		InboundEndpoint:       values["inbound_endpoint"],
		AttestationCiphertext: values["attestation"],
	}, nil
}

var updateLiveSessionRequestedModelScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
    return 0
end
if redis.call('HGET', KEYS[1], 'controller') ~= 'proxy' or redis.call('HGET', KEYS[1], 'controller_owner') ~= ARGV[1] then
    return 0
end
redis.call('HSET', KEYS[1], 'session_requested_model', ARGV[2])
return 1
`)

// UpdateLiveSessionRequestedModel preserves the lifecycle fields and TTL while
// persisting an acknowledged model update under the current sideband owner.
func (c *gatewayCache) UpdateLiveSessionRequestedModel(ctx context.Context, callHash, owner, model string) error {
	updated, err := updateLiveSessionRequestedModelScript.Run(ctx, c.rdb, []string{liveCallKey(callHash)}, owner, model).Int()
	if err != nil {
		return err
	}
	if updated != 1 {
		return service.ErrLiveControllerChanged
	}
	return nil
}

func (c *gatewayCache) ClaimLiveController(ctx context.Context, callHash, controller, owner string) (bool, error) {
	result, err := claimLiveControllerScript.Run(ctx, c.rdb, []string{liveCallKey(callHash)}, controller, owner).Int()
	return result == 1, err
}

func (c *gatewayCache) GetLiveController(ctx context.Context, callHash string) (string, error) {
	value, err := c.rdb.HGet(ctx, liveCallKey(callHash), "controller").Result()
	if err == redis.Nil {
		return "", service.ErrLiveCallNotFound
	}
	return value, err
}

func (c *gatewayCache) ReleaseLiveController(ctx context.Context, callHash, owner string) (bool, error) {
	result, err := releaseLiveControllerScript.Run(ctx, c.rdb, []string{liveCallKey(callHash)}, owner).Int()
	return result == 1, err
}

func (c *gatewayCache) MarkLiveCallClosed(ctx context.Context, callHash string, ttl time.Duration) (bool, error) {
	result, err := markLiveCallClosedScript.Run(ctx, c.rdb, []string{liveCallKey(callHash)}, int64(ttl.Seconds())).Int()
	return result == 1, err
}
