package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

// 在途请求展示，和余额预留不是同一组 key。
//
//	usage:inflight:{uid}           HASH  field=requestID value=JSON
//	usage:inflight:users           SET   有在途请求的 userID，管理员列表只读这个集合
//	usage:inflight:done:{uid}:{id} STRING 结束墓碑，挡住迟到的刷新把行写回来
//
// ponytail: 管理员一次最多展开 500 个用户。超过再改成按用户分页，不要 SCAN。
const (
	usageInflightUsersKey       = "usage:inflight:users"
	usageInflightTTL            = time.Hour
	usageInflightDoneTTL        = 2 * time.Minute
	usageInflightUserCap        = 500
	usageInflightBatchChunkSize = 200
)

type usageInflightCache struct {
	rdb *redis.Client
}

var _ service.UsageInflightStore = (*usageInflightCache)(nil)
var _ service.UsageInflightBatchStore = (*usageInflightCache)(nil)

func NewUsageInflightCache(rdb *redis.Client) service.UsageInflightStore {
	return &usageInflightCache{rdb: rdb}
}

const usageInflightHeartbeatStale = 60 * time.Second

// usageInflightLive 超过 1 分钟没有心跳的行当结束。旧数据没有 updated_at，就用开始时间。
func usageInflightLive(snap service.UsageInflightSnapshot, now time.Time) bool {
	if snap.ExpiresAtMs > 0 && snap.ExpiresAtMs <= now.UnixMilli() {
		return false
	}
	stamp := snap.UpdatedAt
	if stamp.IsZero() {
		stamp = snap.StartedAt
	}
	return !stamp.IsZero() && now.Sub(stamp) <= usageInflightHeartbeatStale
}

func usageInflightHashKey(userID int64) string {
	return fmt.Sprintf("usage:inflight:{%d}", userID)
}

func usageInflightDoneKey(userID int64, requestID string) string {
	return fmt.Sprintf("usage:inflight:done:{%d}:%s", userID, requestID)
}

func (c *usageInflightCache) Save(ctx context.Context, snap service.UsageInflightSnapshot) error {
	if c == nil || c.rdb == nil || snap.UserID <= 0 || snap.RequestID == "" {
		return nil
	}
	done, err := c.rdb.Exists(ctx, usageInflightDoneKey(snap.UserID, snap.RequestID)).Result()
	if err != nil || done > 0 {
		return err
	}
	snap.ExpiresAtMs = time.Now().Add(usageInflightTTL).UnixMilli()
	payload, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	hashKey := usageInflightHashKey(snap.UserID)
	if err := c.rdb.HSet(ctx, hashKey, snap.RequestID, payload).Err(); err != nil {
		return err
	}
	_ = c.rdb.PExpire(ctx, hashKey, usageInflightTTL).Err()
	return c.rdb.SAdd(ctx, usageInflightUsersKey, strconv.FormatInt(snap.UserID, 10)).Err()
}

// sremIfUsageInflightHashEmptyScript atomically verifies HLEN == 0 before
// removing each user from usage:inflight:users, preventing a concurrent Save
// from having its newly registered user evicted by a stale HLEN read.
var sremIfUsageInflightHashEmptyScript = redis.NewScript(`
local usersKey = KEYS[1]
local removed = 0
for i = 2, #KEYS do
	local ok, n = pcall(redis.call, 'HLEN', KEYS[i])
	if ok and n == 0 then
		removed = removed + redis.call('SREM', usersKey, ARGV[i-1])
	end
end
return removed
`)

func (c *usageInflightCache) removeEmptyUsers(ctx context.Context, userIDs []int64) error {
	if len(userIDs) == 0 {
		return nil
	}
	keys := make([]string, 0, len(userIDs)+1)
	keys = append(keys, usageInflightUsersKey)
	args := make([]any, 0, len(userIDs))
	for _, userID := range userIDs {
		keys = append(keys, usageInflightHashKey(userID))
		args = append(args, strconv.FormatInt(userID, 10))
	}
	return sremIfUsageInflightHashEmptyScript.Run(ctx, c.rdb, keys, args...).Err()
}

func (c *usageInflightCache) Delete(ctx context.Context, userID int64, requestID string) error {
	if c == nil || c.rdb == nil || userID <= 0 || requestID == "" {
		return nil
	}
	_ = c.rdb.Set(ctx, usageInflightDoneKey(userID, requestID), "1", usageInflightDoneTTL).Err()
	hashKey := usageInflightHashKey(userID)
	if err := c.rdb.HDel(ctx, hashKey, requestID).Err(); err != nil {
		return err
	}
	left, err := c.rdb.HLen(ctx, hashKey).Result()
	if err != nil || left > 0 {
		return err
	}
	return c.removeEmptyUsers(ctx, []int64{userID})
}

func (c *usageInflightCache) SaveBatch(ctx context.Context, snaps []service.UsageInflightSnapshot) error {
	if c == nil || c.rdb == nil || len(snaps) == 0 {
		return nil
	}
	valid := make([]service.UsageInflightSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		if snap.UserID > 0 && strings.TrimSpace(snap.RequestID) != "" {
			valid = append(valid, snap)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	var firstErr error
	for start := 0; start < len(valid); start += usageInflightBatchChunkSize {
		end := min(start+usageInflightBatchChunkSize, len(valid))
		chunk := valid[start:end]

		doneKeys := make([]string, len(chunk))
		for i, snap := range chunk {
			doneKeys[i] = usageInflightDoneKey(snap.UserID, snap.RequestID)
		}
		doneVals, err := c.rdb.MGet(ctx, doneKeys...).Result()
		if err != nil {
			return err
		}

		expiresAtMs := time.Now().Add(usageInflightTTL).UnixMilli()
		pipe := c.rdb.Pipeline()
		seenUsers := make(map[int64]struct{}, len(chunk))
		uniqueUsers := make([]int64, 0, len(chunk))
		written := 0
		for i, snap := range chunk {
			if i < len(doneVals) && doneVals[i] != nil {
				continue
			}
			snap.ExpiresAtMs = expiresAtMs
			payload, marshalErr := json.Marshal(snap)
			if marshalErr != nil {
				if firstErr == nil {
					firstErr = marshalErr
				}
				continue
			}
			pipe.HSet(ctx, usageInflightHashKey(snap.UserID), snap.RequestID, payload)
			written++
			if _, ok := seenUsers[snap.UserID]; !ok {
				seenUsers[snap.UserID] = struct{}{}
				uniqueUsers = append(uniqueUsers, snap.UserID)
			}
		}
		if written == 0 {
			continue
		}
		userMembers := make([]any, 0, len(uniqueUsers))
		for _, userID := range uniqueUsers {
			pipe.PExpire(ctx, usageInflightHashKey(userID), usageInflightTTL)
			userMembers = append(userMembers, strconv.FormatInt(userID, 10))
		}
		pipe.SAdd(ctx, usageInflightUsersKey, userMembers...)
		if _, err := pipe.Exec(ctx); err != nil {
			var redisErr redis.Error
			if !errors.As(err, &redisErr) {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (c *usageInflightCache) DeleteBatch(ctx context.Context, keys []service.UsageInflightKey) error {
	if c == nil || c.rdb == nil || len(keys) == 0 {
		return nil
	}
	valid := make([]service.UsageInflightKey, 0, len(keys))
	for _, key := range keys {
		if key.UserID > 0 && strings.TrimSpace(key.RequestID) != "" {
			valid = append(valid, key)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	type userHLenCmd struct {
		userID int64
		cmd    *redis.IntCmd
	}
	var firstErr error
	for start := 0; start < len(valid); start += usageInflightBatchChunkSize {
		end := min(start+usageInflightBatchChunkSize, len(valid))
		chunk := valid[start:end]

		seenKey := make(map[service.UsageInflightKey]struct{}, len(chunk))
		userOrder := make([]int64, 0, len(chunk))
		userFields := make(map[int64][]string, len(chunk))

		pipe := c.rdb.Pipeline()
		for _, key := range chunk {
			if _, dup := seenKey[key]; dup {
				continue
			}
			seenKey[key] = struct{}{}
			pipe.Set(ctx, usageInflightDoneKey(key.UserID, key.RequestID), "1", usageInflightDoneTTL)
			if _, exists := userFields[key.UserID]; !exists {
				userOrder = append(userOrder, key.UserID)
			}
			userFields[key.UserID] = append(userFields[key.UserID], key.RequestID)
		}
		hlenCmds := make([]userHLenCmd, 0, len(userOrder))
		for _, userID := range userOrder {
			hashKey := usageInflightHashKey(userID)
			pipe.HDel(ctx, hashKey, userFields[userID]...)
			hlenCmds = append(hlenCmds, userHLenCmd{
				userID: userID,
				cmd:    pipe.HLen(ctx, hashKey),
			})
		}
		if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
			var redisErr redis.Error
			if !errors.As(err, &redisErr) {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
		}

		emptyUsers := make([]int64, 0, len(hlenCmds))
		for _, item := range hlenCmds {
			left, cmdErr := item.cmd.Result()
			if cmdErr == nil && left == 0 {
				emptyUsers = append(emptyUsers, item.userID)
			}
		}
		if len(emptyUsers) > 0 {
			if err := c.removeEmptyUsers(ctx, emptyUsers); err != nil {
				var redisErr redis.Error
				if !errors.As(err, &redisErr) {
					return err
				}
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

func (c *usageInflightCache) ListUser(ctx context.Context, userID int64) ([]service.UsageInflightSnapshot, error) {
	if c == nil || c.rdb == nil || userID <= 0 {
		return nil, nil
	}
	hashKey := usageInflightHashKey(userID)
	raw, err := c.rdb.HGetAll(ctx, hashKey).Result()
	if err != nil || len(raw) == 0 {
		if err == nil {
			_ = c.rdb.SRem(ctx, usageInflightUsersKey, strconv.FormatInt(userID, 10)).Err()
		}
		return nil, err
	}
	now := time.Now()
	out := make([]service.UsageInflightSnapshot, 0, len(raw))
	var expired []string
	for field, payload := range raw {
		var snap service.UsageInflightSnapshot
		if json.Unmarshal([]byte(payload), &snap) != nil || !usageInflightLive(snap, now) {
			expired = append(expired, field)
			continue
		}
		out = append(out, snap)
	}
	if len(expired) > 0 {
		_ = c.rdb.HDel(ctx, hashKey, expired...).Err()
	}
	if len(out) == 0 {
		_ = c.rdb.SRem(ctx, usageInflightUsersKey, strconv.FormatInt(userID, 10)).Err()
	}
	return out, nil
}

func (c *usageInflightCache) ListAll(ctx context.Context) ([]service.UsageInflightSnapshot, error) {
	if c == nil || c.rdb == nil {
		return nil, nil
	}
	ids, err := c.rdb.SMembers(ctx, usageInflightUsersKey).Result()
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	if len(ids) > usageInflightUserCap {
		ids = ids[:usageInflightUserCap]
	}
	pipe := c.rdb.Pipeline()
	type inflightHashCmd struct {
		userID int64
		id     string
		cmd    *redis.MapStringStringCmd
	}
	cmds := make([]inflightHashCmd, 0, len(ids))
	for _, id := range ids {
		userID, convErr := strconv.ParseInt(id, 10, 64)
		if convErr != nil {
			pipe.SRem(ctx, usageInflightUsersKey, id)
			continue
		}
		cmds = append(cmds, inflightHashCmd{userID: userID, id: id, cmd: pipe.HGetAll(ctx, usageInflightHashKey(userID))})
	}
	if _, err = pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	now := time.Now()
	out := make([]service.UsageInflightSnapshot, 0, len(cmds))
	stale := make([]string, 0)
	type inflightDrop struct {
		userID int64
		field  string
	}
	drops := make([]inflightDrop, 0)
	for _, item := range cmds {
		raw, cmdErr := item.cmd.Result()
		if cmdErr != nil || len(raw) == 0 {
			if cmdErr == nil || cmdErr == redis.Nil {
				stale = append(stale, item.id)
			}
			continue
		}
		live := 0
		for field, payload := range raw {
			var snap service.UsageInflightSnapshot
			if json.Unmarshal([]byte(payload), &snap) != nil || !usageInflightLive(snap, now) {
				drops = append(drops, inflightDrop{userID: item.userID, field: field})
				continue
			}
			live++
			out = append(out, snap)
		}
		if live == 0 {
			stale = append(stale, item.id)
		}
	}
	if len(drops) > 0 {
		clean := c.rdb.Pipeline()
		for _, drop := range drops {
			clean.HDel(ctx, usageInflightHashKey(drop.userID), drop.field)
		}
		_, _ = clean.Exec(ctx)
	}
	if len(stale) > 0 {
		clean := c.rdb.Pipeline()
		for _, id := range stale {
			clean.SRem(ctx, usageInflightUsersKey, id)
		}
		_, _ = clean.Exec(ctx)
	}
	return out, nil
}
