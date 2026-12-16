package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// GetSessionAccountIDs fetches multiple sticky-session bindings in a single MGET round-trip.
func (c *gatewayCache) GetSessionAccountIDs(ctx context.Context, groupID int64, sessionHashes []string) (map[string]int64, error) {
	result := make(map[string]int64, len(sessionHashes))
	if len(sessionHashes) == 0 {
		return result, nil
	}
	keys := make([]string, len(sessionHashes))
	for i, hash := range sessionHashes {
		keys[i] = buildSessionKey(groupID, hash)
	}
	values, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	for i, raw := range values {
		if raw == nil || i >= len(sessionHashes) {
			continue
		}
		var text string
		switch v := raw.(type) {
		case string:
			text = v
		case []byte:
			text = string(v)
		default:
			return nil, fmt.Errorf("unexpected sticky session cache type: %T", raw)
		}
		id, parseErr := strconv.ParseInt(text, 10, 64)
		if parseErr != nil {
			return nil, parseErr
		}
		result[sessionHashes[i]] = id
	}
	return result, nil
}

// SetSessionAccountIDs writes multiple sticky-session bindings in one Redis pipeline round-trip.
func (c *gatewayCache) SetSessionAccountIDs(ctx context.Context, groupID int64, entries map[string]int64, ttl time.Duration) error {
	if len(entries) == 0 {
		return nil
	}
	type binding struct {
		key       string
		failedKey string
		accountID int64
	}
	items := make([]binding, 0, len(entries))
	for hash, accountID := range entries {
		if hash == "" || accountID <= 0 {
			continue
		}
		key := buildSessionKey(groupID, hash)
		items = append(items, binding{
			key:       key,
			failedKey: fmt.Sprintf("%s:failed:%d", key, accountID),
			accountID: accountID,
		})
	}
	if len(items) == 0 {
		return nil
	}
	ttlMs := ttl.Milliseconds()
	execPipeline := func() error {
		pipe := c.rdb.Pipeline()
		for _, item := range items {
			setHealthySessionScript.EvalSha(ctx, pipe, []string{item.key, item.failedKey}, item.accountID, ttlMs)
		}
		_, err := pipe.Exec(ctx)
		return err
	}
	err := execPipeline()
	if err != nil && strings.Contains(err.Error(), "NOSCRIPT") {
		if loadErr := setHealthySessionScript.Load(ctx, c.rdb).Err(); loadErr != nil {
			return loadErr
		}
		return execPipeline()
	}
	return err
}

// SetSessionAccountIDsWithTTLs writes multiple sticky-session bindings with
// independent TTLs in a single Redis pipeline round-trip.
func (c *gatewayCache) SetSessionAccountIDsWithTTLs(ctx context.Context, groupID int64, entries []service.GatewaySessionTTLBinding) error {
	if len(entries) == 0 {
		return nil
	}
	type binding struct {
		key       string
		failedKey string
		accountID int64
		ttlMs     int64
	}
	items := make([]binding, 0, len(entries))
	for _, entry := range entries {
		if entry.SessionHash == "" || entry.AccountID <= 0 || entry.TTL <= 0 {
			continue
		}
		ttlMs := entry.TTL.Milliseconds()
		if ttlMs <= 0 {
			continue
		}
		key := buildSessionKey(groupID, entry.SessionHash)
		items = append(items, binding{
			key:       key,
			failedKey: fmt.Sprintf("%s:failed:%d", key, entry.AccountID),
			accountID: entry.AccountID,
			ttlMs:     ttlMs,
		})
	}
	if len(items) == 0 {
		return nil
	}
	execPipeline := func() error {
		pipe := c.rdb.Pipeline()
		for _, item := range items {
			setHealthySessionScript.EvalSha(ctx, pipe, []string{item.key, item.failedKey}, item.accountID, item.ttlMs)
		}
		_, err := pipe.Exec(ctx)
		return err
	}
	err := execPipeline()
	if err != nil && strings.Contains(err.Error(), "NOSCRIPT") {
		if loadErr := setHealthySessionScript.Load(ctx, c.rdb).Err(); loadErr != nil {
			return loadErr
		}
		return execPipeline()
	}
	return err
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

// InvalidateFailedSessionsBatch invalidates multiple sticky-session keys (e.g.
// OpenAI primary + legacy) and records the user-level failed account in one
// Redis pipeline round-trip.
func (c *gatewayCache) InvalidateFailedSessionsBatch(ctx context.Context, groupID, userID int64, sessionHashes []string, accountID int64) error {
	if len(sessionHashes) == 0 {
		if userID <= 0 {
			return nil
		}
		return c.InvalidateFailedSession(ctx, groupID, userID, "", accountID)
	}
	if len(sessionHashes) == 1 {
		return c.InvalidateFailedSession(ctx, groupID, userID, sessionHashes[0], accountID)
	}
	now := time.Now().Unix()
	userKey := fmt.Sprintf("upstream_failed_user:%d:%d", groupID, userID)
	execPipeline := func() error {
		pipe := c.rdb.Pipeline()
		userRecorded := false
		for _, sessionHash := range sessionHashes {
			hasSession := 0
			if sessionHash != "" {
				hasSession = 1
			}
			hasUser := 0
			if userID > 0 && !userRecorded {
				hasUser = 1
				userRecorded = true
			}
			if hasSession == 0 && hasUser == 0 {
				continue
			}
			key := buildSessionKey(groupID, sessionHash)
			invalidateFailedSessionScript.EvalSha(
				ctx,
				pipe,
				[]string{key, fmt.Sprintf("%s:failed:%d", key, accountID), userKey},
				accountID, now, now+60, hasSession, hasUser,
			)
		}
		_, err := pipe.Exec(ctx)
		return err
	}
	err := execPipeline()
	if err != nil && strings.Contains(err.Error(), "NOSCRIPT") {
		if loadErr := invalidateFailedSessionScript.Load(ctx, c.rdb).Err(); loadErr != nil {
			return loadErr
		}
		return execPipeline()
	}
	return err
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

// FailedUserAccountsBatch fetches recent failed accounts across multiple
// candidate groups in a single Redis pipeline round-trip.
func (c *gatewayCache) FailedUserAccountsBatch(ctx context.Context, groupIDs []int64, userID int64) (map[int64][]int64, error) {
	result := make(map[int64][]int64, len(groupIDs))
	if len(groupIDs) == 0 || userID <= 0 {
		return result, nil
	}
	minScore := fmt.Sprintf("(%d", time.Now().Unix())
	pipe := c.rdb.Pipeline()
	cmds := make([]*redis.StringSliceCmd, len(groupIDs))
	for i, gid := range groupIDs {
		cmds[i] = pipe.ZRangeArgs(ctx, redis.ZRangeArgs{
			Key:     fmt.Sprintf("upstream_failed_user:%d:%d", gid, userID),
			Start:   minScore,
			Stop:    "+inf",
			ByScore: true,
		})
	}
	_, _ = pipe.Exec(ctx)
	var firstErr error
	for i, cmd := range cmds {
		values, err := cmd.Result()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		ids := make([]int64, 0, len(values))
		for _, value := range values {
			if id, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil {
				ids = append(ids, id)
			}
		}
		result[groupIDs[i]] = ids
	}
	return result, firstErr
}

// PrefetchSessionAndFailedAccounts pipelines sticky-session lookup(s) together
// with per-group failed-user-account zset reads into a single Redis round-trip.
func (c *gatewayCache) PrefetchSessionAndFailedAccounts(
	ctx context.Context,
	stickyGroupID int64,
	sessionHashes []string,
	failedGroupIDs []int64,
	userID int64,
) (map[string]int64, map[int64][]int64, error) {
	sessions := make(map[string]int64, len(sessionHashes))
	failed := make(map[int64][]int64, len(failedGroupIDs))
	if len(sessionHashes) == 0 && (len(failedGroupIDs) == 0 || userID <= 0) {
		return sessions, failed, nil
	}
	pipe := c.rdb.Pipeline()
	var sessionCmd *redis.SliceCmd
	if len(sessionHashes) > 0 {
		keys := make([]string, len(sessionHashes))
		for i, hash := range sessionHashes {
			keys[i] = buildSessionKey(stickyGroupID, hash)
		}
		sessionCmd = pipe.MGet(ctx, keys...)
	}
	var failedCmds []*redis.StringSliceCmd
	if len(failedGroupIDs) > 0 && userID > 0 {
		minScore := fmt.Sprintf("(%d", time.Now().Unix())
		failedCmds = make([]*redis.StringSliceCmd, len(failedGroupIDs))
		for i, gid := range failedGroupIDs {
			failedCmds[i] = pipe.ZRangeArgs(ctx, redis.ZRangeArgs{
				Key:     fmt.Sprintf("upstream_failed_user:%d:%d", gid, userID),
				Start:   minScore,
				Stop:    "+inf",
				ByScore: true,
			})
		}
	}
	_, _ = pipe.Exec(ctx)

	var sessionErr error
	if sessionCmd != nil {
		values, err := sessionCmd.Result()
		if err != nil {
			sessionErr = err
		} else {
			for i, raw := range values {
				if i >= len(sessionHashes) {
					break
				}
				if raw == nil {
					sessions[sessionHashes[i]] = 0
					continue
				}
				var text string
				switch v := raw.(type) {
				case string:
					text = v
				case []byte:
					text = string(v)
				default:
					sessionErr = fmt.Errorf("unexpected sticky session cache type: %T", raw)
					continue
				}
				id, parseErr := strconv.ParseInt(text, 10, 64)
				if parseErr != nil {
					sessionErr = parseErr
					continue
				}
				sessions[sessionHashes[i]] = id
			}
		}
	}

	for i, cmd := range failedCmds {
		values, err := cmd.Result()
		if err != nil {
			continue
		}
		ids := make([]int64, 0, len(values))
		for _, value := range values {
			if id, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil {
				ids = append(ids, id)
			}
		}
		failed[failedGroupIDs[i]] = ids
	}

	return sessions, failed, sessionErr
}

func (c *gatewayCache) RefreshSessionTTL(ctx context.Context, groupID int64, sessionHash string, ttl time.Duration) error {
	key := buildSessionKey(groupID, sessionHash)
	return c.rdb.Expire(ctx, key, ttl).Err()
}

// RefreshSessionTTLs refreshes multiple sticky-session TTLs in one Redis
// pipeline round-trip.
func (c *gatewayCache) RefreshSessionTTLs(ctx context.Context, groupID int64, entries []service.GatewaySessionTTLRefresh) error {
	if len(entries) == 0 {
		return nil
	}
	pipe := c.rdb.Pipeline()
	queued := 0
	for _, entry := range entries {
		if entry.SessionHash == "" || entry.TTL <= 0 {
			continue
		}
		pipe.Expire(ctx, buildSessionKey(groupID, entry.SessionHash), entry.TTL)
		queued++
	}
	if queued == 0 {
		return nil
	}
	_, err := pipe.Exec(ctx)
	return err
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

// DeleteSessionAccountIDs removes multiple sticky-session bindings in a single
// Redis DEL command.
func (c *gatewayCache) DeleteSessionAccountIDs(ctx context.Context, groupID int64, sessionHashes []string) error {
	if len(sessionHashes) == 0 {
		return nil
	}
	keys := make([]string, 0, len(sessionHashes))
	for _, hash := range sessionHashes {
		if hash == "" {
			continue
		}
		keys = append(keys, buildSessionKey(groupID, hash))
	}
	if len(keys) == 0 {
		return nil
	}
	return c.rdb.Del(ctx, keys...).Err()
}

// compareAndBindStickySessionScript writes the served account unless another
// request rebound the key during the forward. ARGV[1] is the account, ARGV[2]
// the TTL in milliseconds and ARGV[3..] the accounts this request failed over
// from, which it may have written itself. A key already holding the account only
// gets its TTL refreshed; a missing key and one holding a replaceable account
// are written; any other value is left alone and 0 is returned.
var compareAndBindStickySessionScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if current == ARGV[1] then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
  return 1
end
if current == false then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
  return 1
end
for i = 3, #ARGV do
  if current == ARGV[i] then
    redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
    return 1
  end
end
return 0
`)

func (c *gatewayCache) CompareAndBindSessionAccountID(ctx context.Context, groupID int64, sessionHash string, accountID int64, replaceableAccountIDs []int64, ttl time.Duration) (bool, error) {
	if c == nil || c.rdb == nil {
		return false, errors.New("gateway cache unavailable")
	}
	if strings.TrimSpace(sessionHash) == "" || ttl <= 0 {
		return false, errors.New("invalid sticky session bind")
	}
	// The bound values are stored as decimal strings (see SetSessionAccountID).
	args := make([]any, 0, 2+len(replaceableAccountIDs))
	args = append(args, strconv.FormatInt(accountID, 10), ttl.Milliseconds())
	for _, replaceableAccountID := range replaceableAccountIDs {
		args = append(args, strconv.FormatInt(replaceableAccountID, 10))
	}
	n, err := compareAndBindStickySessionScript.Run(
		ctx,
		c.rdb,
		[]string{buildSessionKey(groupID, sessionHash)},
		args...,
	).Int()
	return n == 1, err
}

var _ service.GatewayStickySessionCompareCache = (*gatewayCache)(nil)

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
var _ service.RouteGroupBindingDeleter = (*gatewayCache)(nil)

var compareAndDeleteRouteGroupScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if current == false or current ~= ARGV[1] then
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`)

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

// DeleteRouteGroup atomically removes a session's group binding only if it still
// points to expectedGroupID, preventing a late cleanup from erasing a newer binding.
func (c *gatewayCache) DeleteRouteGroup(ctx context.Context, apiKeyID int64, model, sessionHash string, expectedGroupID int64) error {
	if c == nil || c.rdb == nil || apiKeyID <= 0 || sessionHash == "" || expectedGroupID <= 0 {
		return nil
	}
	return compareAndDeleteRouteGroupScript.Run(ctx, c.rdb, []string{buildRouteGroupKey(apiKeyID, model, sessionHash)}, strconv.FormatInt(expectedGroupID, 10)).Err()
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
// 从 48 小时缩至 12 小时，防止 Redis 中 reasoning_content:* 长期堆积占满内存/Swap；
// 当前未暴露独立配置项，如需调整直接修改此常量。
const reasoningContentDefaultTTL = 12 * time.Hour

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
	cyberSessionScopeCacheTTL        = 5 * time.Second
	cyberSessionScopeCacheMaxEntries = 4096
)

// setCyberSessionScopeWithFirstTurnScript atomically writes every exact block
// key (cyber_session_block:<k>) with its own independent TTL and updates the
// single scope key (cyber_session_scope:<scope>) with per-fingerprint expiry
// timestamps ("v2\n<fp>@<expMs>\t...").
//
// Rolling-upgrade, per-key TTL & overflow safety:
//   - Always writing cyber_session_block:<k> guarantees mixed-version canary
//     compatibility: older v2.4.11 nodes immediately see blocks written by new
//     nodes, and if an older node overwrites scope with "1", new nodes fall
//     back to MGET without losing any previously recorded block.
//   - Each exact block key keeps its own independent Redis PX TTL, and each v2
//     first-turn entry records its own expMs so a later refusal never extends
//     an earlier conversation's block or first-turn entry.
//   - If scope is already legacy ("1"), firstTurnFP is empty or contains wire
//     delimiters (\n, \t, \r, @), the existing scope value is malformed, or
//     live entries would exceed maxFirstTurns, scope stays/downgrades to "1"
//     while preserving max(curPTTL, ttlMs) and every live exact block key.
//
// KEYS[1] = cyber_session_scope:<scope>
// KEYS[2..#KEYS] = cyber_session_block:<k>
// ARGV[1] = firstTurnFP, ARGV[2] = ttlMs, ARGV[3] = nowMs, ARGV[4] = maxFirstTurns
var setCyberSessionScopeWithFirstTurnScript = redis.NewScript(`
local scopeKey = KEYS[1]
local fp = ARGV[1]
local ttlMs = tonumber(ARGV[2]) or 0
local nowMs = tonumber(ARGV[3]) or 0
local maxFirstTurns = tonumber(ARGV[4]) or 64

local function setWithTTL(k, v, ms)
	if ms and ms > 0 then
		redis.call('SET', k, v, 'PX', ms)
	else
		redis.call('SET', k, v)
	end
end

if #KEYS < 2 then
	return 0
end

for i = 2, #KEYS do
	setWithTTL(KEYS[i], '1', ttlMs)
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

if cur == '1' then
	setWithTTL(scopeKey, '1', scopeTTL)
	return 1
end

local badFP = (fp == '' or string.find(fp, '[\n\t\r@]') ~= nil)

local entries = {}
local order = {}
if cur ~= false then
	if string.sub(cur, 1, 3) ~= 'v2\n' then
		setWithTTL(scopeKey, '1', scopeTTL)
		return 1
	end
	local payload = string.sub(cur, 4)
	if payload == '' then
		setWithTTL(scopeKey, '1', scopeTTL)
		return 1
	end
	for token in string.gmatch(payload, '[^\t]+') do
		local item, expStr = string.match(token, '^([^@]+)@(%d+)$')
		if not item or not expStr then
			setWithTTL(scopeKey, '1', scopeTTL)
			return 1
		end
		local exp = tonumber(expStr) or 0
		if exp == 0 or exp > nowMs then
			if entries[item] == nil then
				entries[item] = exp
				order[#order + 1] = item
			elseif entries[item] == 0 or exp == 0 then
				entries[item] = 0
			elseif exp > entries[item] then
				entries[item] = exp
			end
		end
	end
end

if badFP then
	setWithTTL(scopeKey, '1', scopeTTL)
	return 1
end

local newExp = 0
if ttlMs > 0 then
	newExp = nowMs + ttlMs
end

if entries[fp] ~= nil then
	if entries[fp] == 0 or newExp == 0 then
		entries[fp] = 0
	elseif newExp > entries[fp] then
		entries[fp] = newExp
	end
else
	if (#order + 1) > maxFirstTurns then
		setWithTTL(scopeKey, '1', scopeTTL)
		return 1
	end
	entries[fp] = newExp
	order[#order + 1] = fp
end

local encodedParts = {}
for i = 1, #order do
	local item = order[i]
	encodedParts[i] = item .. '@' .. tostring(entries[item])
end
setWithTTL(scopeKey, 'v2\n' .. table.concat(encodedParts, '\t'), scopeTTL)
return 2
`)

// setCyberSessionScopeLegacyScript sets scope to legacy mode ("1") without
// shrinking an existing longer TTL. Because exact blocks are always written
// to cyber_session_block:<k>, downgrading the scope never loses or re-TTLs
// any previously recorded block.
var setCyberSessionScopeLegacyScript = redis.NewScript(`
local scopeKey = KEYS[1]
local ttlMs = tonumber(ARGV[1]) or 0

local curPTTL = redis.call('PTTL', scopeKey)
local scopeTTL = ttlMs
if ttlMs <= 0 or curPTTL == -1 then
	scopeTTL = 0
elseif curPTTL > ttlMs then
	scopeTTL = curPTTL
end

if scopeTTL > 0 then
	redis.call('SET', scopeKey, '1', 'PX', scopeTTL)
else
	redis.call('SET', scopeKey, '1')
end
return 1
`)

func decodeCyberSessionScopeV2(raw string, now time.Time) (map[string]struct{}, bool) {
	if !strings.HasPrefix(raw, cyberSessionScopeV2Prefix) {
		return nil, false
	}
	payload := raw[len(cyberSessionScopeV2Prefix):]
	if payload == "" {
		return nil, false
	}
	nowMs := now.UnixMilli()
	parts := strings.Split(payload, "\t")
	fps := make(map[string]struct{}, len(parts))
	for _, token := range parts {
		at := strings.LastIndexByte(token, '@')
		if at <= 0 || at >= len(token)-1 {
			return nil, false
		}
		expMs, err := strconv.ParseInt(token[at+1:], 10, 64)
		if err != nil || expMs < 0 {
			return nil, false
		}
		if expMs == 0 || expMs > nowMs {
			fps[strings.Clone(token[:at])] = struct{}{}
		}
	}
	return fps, true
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
// coarse scope is activated only after all exact blocks have been stored.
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
		).Err()
	}
	return nil
}

// SetCyberSessionBlockedWithFirstTurn atomically writes each exact block key
// (with its own independent TTL for mixed-version canary compatibility) and
// updates the single scope key with per-fingerprint expiry timestamps in v2
// format, then invalidates the local negative cache.
func (c *gatewayCache) SetCyberSessionBlockedWithFirstTurn(ctx context.Context, scopeKey string, keys []string, firstTurnFP string, ttl time.Duration) error {
	cleanKeys := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if k == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		cleanKeys = append(cleanKeys, k)
	}
	if len(cleanKeys) == 0 {
		return nil
	}
	if scopeKey == "" || len(cleanKeys) > cyberSessionRedisCommandMaxKeys {
		return c.SetCyberSessionBlocked(ctx, scopeKey, cleanKeys, ttl)
	}
	defer c.invalidateCyberSessionScopeCache(scopeKey)
	redisKeys := make([]string, 0, 1+len(cleanKeys))
	redisKeys = append(redisKeys, cyberSessionScopePrefix+scopeKey)
	for _, k := range cleanKeys {
		redisKeys = append(redisKeys, cyberSessionBlockPrefix+k)
	}
	return setCyberSessionScopeWithFirstTurnScript.Run(
		ctx,
		c.rdb,
		redisKeys,
		firstTurnFP,
		cyberSessionTTLMs(ttl),
		c.now().UnixMilli(),
		cyberSessionFirstTurnsMaxEntries,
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
	if fps, ok := decodeCyberSessionScopeV2(val, now); ok {
		return service.CyberSessionScopeState{
			Active:                  true,
			HasCompleteFirstTurnSet: true,
			FirstTurns:              fps,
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

const openAISIWCCapabilityKeyPrefix = "openai:siwc:unsup_cap:"

func buildOpenAISIWCCapabilityKey(accountID int64) string {
	return openAISIWCCapabilityKeyPrefix + strconv.FormatInt(accountID, 10)
}

func (c *gatewayCache) GetOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64) (uint32, bool, error) {
	if c == nil || c.rdb == nil || accountID <= 0 {
		return 0, false, nil
	}
	val, err := c.rdb.Get(ctx, buildOpenAISIWCCapabilityKey(accountID)).Uint64()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, false, nil
		}
		return 0, false, err
	}
	return uint32(val), true, nil
}

func (c *gatewayCache) SetOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64, mask uint32, ttl time.Duration) error {
	if c == nil || c.rdb == nil || accountID <= 0 || mask == 0 || ttl <= 0 {
		return nil
	}
	return c.rdb.Set(ctx, buildOpenAISIWCCapabilityKey(accountID), strconv.FormatUint(uint64(mask), 10), ttl).Err()
}

func (c *gatewayCache) DeleteOpenAISIWCUnsupportedCapabilities(ctx context.Context, accountID int64) error {
	if c == nil || c.rdb == nil || accountID <= 0 {
		return nil
	}
	return c.rdb.Del(ctx, buildOpenAISIWCCapabilityKey(accountID)).Err()
}

var _ service.OpenAISIWCCapabilityRedisCache = (*gatewayCache)(nil)

const (
	openAIFileMetaKeyPrefix  = "openai:file:meta:"
	openAIFileOwnerKeyPrefix = "openai:file:owner:"
	openAIFileMGetBatchSize  = 100
)

func buildOpenAIFileMetaKey(tenant service.OpenAIFileTenant, fileID string) string {
	return fmt.Sprintf("%s%d:%d:%d:%s", openAIFileMetaKeyPrefix, tenant.SubsiteID, tenant.TeamID, tenant.UserID, fileID)
}

func buildOpenAIFileOwnerKey(tenant service.OpenAIFileTenant) string {
	return fmt.Sprintf("%s%d:%d:%d", openAIFileOwnerKeyPrefix, tenant.SubsiteID, tenant.TeamID, tenant.UserID)
}

// saveOpenAIFileScript atomically stores file metadata with its TTL, indexes the
// file under the owner's ZSET, and extends (never shortens) the owner ZSET TTL.
var saveOpenAIFileScript = redis.NewScript(`
	local metaKey = KEYS[1]
	local ownerKey = KEYS[2]
	local payload = ARGV[1]
	local ttlMs = tonumber(ARGV[2])
	local score = tonumber(ARGV[3])
	local fileID = ARGV[4]
	local ownerTtlMs = tonumber(ARGV[5])

	redis.call('SET', metaKey, payload, 'PX', ttlMs)
	redis.call('ZADD', ownerKey, score, fileID)
	local curTtl = redis.call('PTTL', ownerKey)
	if curTtl < ownerTtlMs then
		redis.call('PEXPIRE', ownerKey, ownerTtlMs)
	end
	return 1
`)

func (c *gatewayCache) PingOpenAIFilesStore(ctx context.Context) error {
	if c == nil || c.rdb == nil {
		return service.ErrOpenAIFilesStoreUnavailable
	}
	return c.rdb.Ping(ctx).Err()
}

func (c *gatewayCache) SaveOpenAIFile(ctx context.Context, tenant service.OpenAIFileTenant, record *service.OpenAIFileRecord, ttl time.Duration) error {
	if c == nil || c.rdb == nil {
		return service.ErrOpenAIFilesStoreUnavailable
	}
	if record == nil || !service.ValidateOpenAIFileID(record.FileID) || ttl <= 0 {
		return fmt.Errorf("invalid openai file record")
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		ttlMs = 1000
	}
	ownerTTLMs := ttlMs
	if minOwner := (30 * 24 * time.Hour).Milliseconds(); ownerTTLMs < minOwner {
		ownerTTLMs = minOwner
	}
	metaKey := buildOpenAIFileMetaKey(tenant, record.FileID)
	ownerKey := buildOpenAIFileOwnerKey(tenant)
	return saveOpenAIFileScript.Run(ctx, c.rdb, []string{metaKey, ownerKey}, string(raw), ttlMs, record.CreatedAt, record.FileID, ownerTTLMs).Err()
}

func (c *gatewayCache) GetOpenAIFile(ctx context.Context, tenant service.OpenAIFileTenant, fileID string) (*service.OpenAIFileRecord, error) {
	if c == nil || c.rdb == nil {
		return nil, service.ErrOpenAIFilesStoreUnavailable
	}
	if !service.ValidateOpenAIFileID(fileID) {
		return nil, service.ErrOpenAIFileInvalidID
	}
	metaKey := buildOpenAIFileMetaKey(tenant, fileID)
	raw, err := c.rdb.Get(ctx, metaKey).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, service.ErrOpenAIFileNotFound
		}
		return nil, err
	}
	var rec service.OpenAIFileRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if rec.ExpiresAt > 0 && time.Now().Unix() >= rec.ExpiresAt {
		_ = c.DeleteOpenAIFile(ctx, tenant, fileID)
		return nil, service.ErrOpenAIFileNotFound
	}
	return &rec, nil
}

func (c *gatewayCache) DeleteOpenAIFile(ctx context.Context, tenant service.OpenAIFileTenant, fileID string) error {
	if c == nil || c.rdb == nil {
		return service.ErrOpenAIFilesStoreUnavailable
	}
	if !service.ValidateOpenAIFileID(fileID) {
		return nil
	}
	metaKey := buildOpenAIFileMetaKey(tenant, fileID)
	ownerKey := buildOpenAIFileOwnerKey(tenant)
	pipe := c.rdb.TxPipeline()
	pipe.Del(ctx, metaKey)
	pipe.ZRem(ctx, ownerKey, fileID)
	_, err := pipe.Exec(ctx)
	return err
}

func (c *gatewayCache) ListOpenAIFiles(ctx context.Context, tenant service.OpenAIFileTenant) ([]*service.OpenAIFileRecord, error) {
	if c == nil || c.rdb == nil {
		return nil, service.ErrOpenAIFilesStoreUnavailable
	}
	ownerKey := buildOpenAIFileOwnerKey(tenant)
	fileIDs, err := c.rdb.ZRangeArgs(ctx, redis.ZRangeArgs{
		Key:   ownerKey,
		Start: 0,
		Stop:  -1,
		Rev:   true,
	}).Result()
	if err != nil {
		return nil, err
	}
	if len(fileIDs) == 0 {
		return nil, nil
	}

	nowUnix := time.Now().Unix()
	records := make([]*service.OpenAIFileRecord, 0, len(fileIDs))
	var staleMembers []any

	// Fetch metadata in bounded MGET batches so large owner lists never issue
	// oversized Redis commands.
	for start := 0; start < len(fileIDs); start += openAIFileMGetBatchSize {
		end := start + openAIFileMGetBatchSize
		if end > len(fileIDs) {
			end = len(fileIDs)
		}
		chunkIDs := fileIDs[start:end]
		keys := make([]string, len(chunkIDs))
		for i, id := range chunkIDs {
			keys[i] = buildOpenAIFileMetaKey(tenant, id)
		}
		vals, mgetErr := c.rdb.MGet(ctx, keys...).Result()
		if mgetErr != nil {
			return nil, mgetErr
		}
		for i, raw := range vals {
			id := chunkIDs[i]
			if raw == nil {
				staleMembers = append(staleMembers, id)
				continue
			}
			var rawBytes []byte
			switch v := raw.(type) {
			case string:
				rawBytes = []byte(v)
			case []byte:
				rawBytes = v
			default:
				staleMembers = append(staleMembers, id)
				continue
			}
			var rec service.OpenAIFileRecord
			if unmarshalErr := json.Unmarshal(rawBytes, &rec); unmarshalErr != nil {
				staleMembers = append(staleMembers, id)
				continue
			}
			if rec.ExpiresAt > 0 && nowUnix >= rec.ExpiresAt {
				staleMembers = append(staleMembers, id)
				continue
			}
			records = append(records, &rec)
		}
	}

	if len(staleMembers) > 0 {
		_ = c.rdb.ZRem(ctx, ownerKey, staleMembers...).Err()
	}
	return records, nil
}

func (c *gatewayCache) CountActiveOpenAIFiles(ctx context.Context, tenant service.OpenAIFileTenant) (int, error) {
	records, err := c.ListOpenAIFiles(ctx, tenant)
	if err != nil {
		return 0, err
	}
	return len(records), nil
}

var _ service.OpenAIFilesCache = (*gatewayCache)(nil)
