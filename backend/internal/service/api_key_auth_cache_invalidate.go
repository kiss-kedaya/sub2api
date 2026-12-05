package service

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
)

// InvalidateAuthCacheByKey 清除指定明文个人 API Key 的认证缓存。
// 只应在手上确实有明文时调用（创建 / 轮换 / 尚未回填哈希的历史行）。
func (s *APIKeyService) InvalidateAuthCacheByKey(ctx context.Context, key string) {
	if key == "" {
		return
	}
	s.deleteAuthCache(ctx, s.authCacheKey(key))
}

// invalidateTeamAuthCacheByPlaintext 清除指定明文团队 API Key 的域分离认证缓存，
// 并顺带逐出可能按个人哈希键写入跨实例负缓存的旧记录。
func (s *APIKeyService) invalidateTeamAuthCacheByPlaintext(ctx context.Context, key string) {
	if key == "" {
		return
	}
	s.deleteAuthCache(ctx, s.authTeamCacheKey(key))
	s.deleteAuthCache(ctx, s.authCacheKey(key))
}

// InvalidateAuthCacheByHash 清除指定 key_hash 的认证缓存。
//
// 认证缓存键就是落库的 key_hash（个人为 sha256(明文)，团队为域分离 sha256）。
// 库里不再有明文之后，这是「按一把已存在的 key 失效缓存」的唯一入口：
// 状态变更、配额打满、分组迁移、风控停用、删除等路径都靠它。
func (s *APIKeyService) InvalidateAuthCacheByHash(ctx context.Context, keyHash string) {
	if !IsAPIKeyHash(keyHash) {
		return
	}
	s.deleteAuthCache(ctx, strings.ToLower(keyHash))
}

// InvalidateAuthCacheForAPIKey 按对象里能拿到的凭据标识失效缓存。
// 优先用 KeyHash（新版行只有它）；历史行可能还带着明文，且明文与哈希不一致时
// （key_hash 尚未回填）再按对应作用域哈希补一刀。两份都清不存在的键删除是安全的。
func (s *APIKeyService) InvalidateAuthCacheForAPIKey(ctx context.Context, apiKey *APIKey) {
	if apiKey == nil {
		return
	}
	if apiKey.KeyHash != "" {
		s.InvalidateAuthCacheByHash(ctx, apiKey.KeyHash)
		if apiKey.Key != "" {
			scopedHash := HashAPIKeyForScope(apiKey.Key, apiKey.TeamID)
			if scopedHash != apiKey.KeyHash {
				s.deleteAuthCache(ctx, scopedHash)
			}
		}
		return
	}
	if apiKey.Key != "" {
		s.deleteAuthCache(ctx, HashAPIKeyForScope(apiKey.Key, apiKey.TeamID))
	}
}

// InvalidateAuthCacheByCredential 用于「拿到的可能是 key_hash、也可能是明文」的
// 调用方（删除路径的轻量查询，它只查 COALESCE(key_hash, key) 一种值）。
//
// 这里对哈希、个人明文哈希、团队明文哈希都清一遍：不存在的缓存键删除是安全的，
// 避免去猜「这个 64 位字符串到底是哈希，还是用户自定义的 64 位 hex key」——
// 猜错就会留下一条仍能鉴权的旧缓存。
func (s *APIKeyService) InvalidateAuthCacheByCredential(ctx context.Context, credential string) {
	if credential == "" {
		return
	}
	s.InvalidateAuthCacheByHash(ctx, credential)
	s.deleteAuthCache(ctx, s.authCacheKey(credential))
	s.deleteAuthCache(ctx, s.authTeamCacheKey(credential))
}

// InvalidateAuthCacheByUserID 清除用户相关的 API Key 认证缓存。
// 批量查询返回的是 key_hash（不再读明文），因此直接按哈希失效；
// 剥离上游请求取消信号并使用有界超时（带一次重试），避免请求取消跳过失效导致旧授权残留。
func (s *APIKeyService) InvalidateAuthCacheByUserID(ctx context.Context, userID int64) {
	if s == nil || userID <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseCtx := context.WithoutCancel(ctx)
	// Always bump local & shared user auth epoch BEFORE key-hash enumeration so
	// concurrent personal-key fills that read pre-freeze DB state cannot publish
	// stale snapshots even if ListKeyHashesByUserID later fails.
	s.bumpLocalUserAuthGen(userID)
	var nextEpoch int64
	if epochCache, ok := s.cache.(UserAuthEpochCache); ok {
		epochCtx, epochCancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		ep, epErr := epochCache.BumpUserAuthEpoch(epochCtx, userID)
		epochCancel()
		if epErr == nil && ep > 0 {
			nextEpoch = ep
			s.advanceLocalUserAuthEpoch(userID, ep)
		}
	}
	if s.cache != nil {
		pubCtx, pubCancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		_ = s.cache.PublishAuthCacheInvalidation(pubCtx, formatUserAuthCacheInvalidation(userID, nextEpoch))
		pubCancel()
	}
	if s.apiKeyRepo == nil {
		return
	}
	lookupCtx, lookupCancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
	hashes, err := s.apiKeyRepo.ListKeyHashesByUserID(lookupCtx, userID)
	lookupCancel()
	if err != nil {
		retryCtx, retryCancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		hashes, err = s.apiKeyRepo.ListKeyHashesByUserID(retryCtx, userID)
		retryCancel()
		if err != nil {
			logger.LegacyPrintf("service.api_key_auth_cache", "Warning: list key hashes for user %d invalidation failed: %v", userID, err)
			return
		}
	}
	s.deleteAuthCacheByHashes(baseCtx, hashes)
}

// InvalidateAuthCacheByGroupID 清除分组相关的 API Key 认证缓存。
func (s *APIKeyService) InvalidateAuthCacheByGroupID(ctx context.Context, groupID int64) {
	if s == nil || s.apiKeyRepo == nil || groupID <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseCtx := context.WithoutCancel(ctx)
	lookupCtx, lookupCancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
	hashes, err := s.apiKeyRepo.ListKeyHashesByGroupID(lookupCtx, groupID)
	lookupCancel()
	if err != nil {
		retryCtx, retryCancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		hashes, err = s.apiKeyRepo.ListKeyHashesByGroupID(retryCtx, groupID)
		retryCancel()
		if err != nil {
			logger.LegacyPrintf("service.api_key_auth_cache", "Warning: list key hashes for group %d invalidation failed: %v", groupID, err)
			return
		}
	}
	s.deleteAuthCacheByHashes(baseCtx, hashes)
}

// InvalidateAuthCacheByTeamID 清除团队下全部 API Key 的认证缓存。
// 先推进本地与共享 Redis 团队级 auth epoch 并广播团队失效事件，确保即便
// ListKeyHashesByTeamID 两次查库均失败，所有网关实例的 L1/L2 缓存也会立刻拒绝旧团队快照。
func (s *APIKeyService) InvalidateAuthCacheByTeamID(ctx context.Context, teamID int64) {
	if s == nil || teamID <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.bumpLocalTeamAuthGen(teamID)
	if s.cache != nil {
		epochCtx, epochCancel := context.WithTimeout(context.WithoutCancel(ctx), cacheWriteTimeout)
		var newEpoch int64
		if epochCache, ok := s.cache.(TeamAuthEpochCache); ok {
			if bumped, err := epochCache.BumpTeamAuthEpoch(epochCtx, teamID); err == nil && bumped > 0 {
				newEpoch = bumped
				s.advanceLocalTeamAuthEpoch(teamID, bumped)
			} else if err != nil {
				logger.LegacyPrintf("service.api_key_auth_cache", "Warning: bump team %d auth epoch failed: %v", teamID, err)
			}
		}
		if err := s.cache.PublishAuthCacheInvalidation(epochCtx, formatTeamAuthCacheInvalidation(teamID, newEpoch)); err != nil {
			logger.LegacyPrintf("service.api_key_auth_cache", "Warning: publish team %d auth invalidation failed: %v", teamID, err)
		}
		epochCancel()
	}
	if s.apiKeyRepo == nil {
		return
	}
	repo, ok := s.apiKeyRepo.(TeamAPIKeyRepository)
	if !ok {
		return
	}
	hashes, err := repo.ListKeyHashesByTeamID(ctx, teamID)
	if err != nil {
		// Retry once against a non-cancelled short-timeout context so transient
		// request cancellations do not leave stale team snapshots in L1/L2 cache
		// while DB outbox rows drain.
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cacheWriteTimeout)
		defer cancel()
		hashes, err = repo.ListKeyHashesByTeamID(retryCtx, teamID)
		if err != nil {
			logger.LegacyPrintf("service.api_key_auth_cache", "Warning: list team %d key hashes for cache invalidation failed (team epoch already bumped): %v", teamID, err)
			return
		}
		s.deleteAuthCacheByHashes(retryCtx, hashes)
		return
	}
	s.deleteAuthCacheByHashes(ctx, hashes)
}

// InvalidateAuthCacheByTeamAndUserID 清除团队内指定成员的 API Key 认证缓存。
func (s *APIKeyService) InvalidateAuthCacheByTeamAndUserID(ctx context.Context, teamID, userID int64) {
	if s == nil || s.apiKeyRepo == nil || teamID <= 0 || userID <= 0 {
		return
	}
	repo, ok := s.apiKeyRepo.(TeamAPIKeyRepository)
	if !ok {
		return
	}
	hashes, err := repo.ListKeyHashesByTeamAndUserID(ctx, teamID, userID)
	if err != nil {
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cacheWriteTimeout)
		defer cancel()
		hashes, err = repo.ListKeyHashesByTeamAndUserID(retryCtx, teamID, userID)
		if err != nil {
			logger.LegacyPrintf("service.api_key_auth_cache", "Warning: list team %d user %d key hashes failed, falling back to user-wide invalidation: %v", teamID, userID, err)
			s.InvalidateAuthCacheByUserID(retryCtx, userID)
			return
		}
		s.deleteAuthCacheByHashes(retryCtx, hashes)
		return
	}
	s.deleteAuthCacheByHashes(ctx, hashes)
}

func (s *APIKeyService) deleteAuthCacheByHashes(ctx context.Context, hashes []string) {
	if len(hashes) == 0 {
		return
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	for _, hash := range hashes {
		keyCtx, cancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		s.InvalidateAuthCacheByHash(keyCtx, hash)
		cancel()
	}
}

// InvalidateAuthCacheByAPIKeyID 按 API Key ID 查询凭据标识并立即逐出认证缓存。
// 返回 true 表示已精准触发该 Key 的失效；查不到或仓储不可用时返回 false，供调用方降级按 userID 失效。
func (s *APIKeyService) InvalidateAuthCacheByAPIKeyID(ctx context.Context, apiKeyID int64) bool {
	if s == nil || s.apiKeyRepo == nil || apiKeyID <= 0 {
		return false
	}
	credential, _, err := s.apiKeyRepo.GetKeyHashAndOwnerID(ctx, apiKeyID)
	if err != nil || credential == "" {
		return false
	}
	s.InvalidateAuthCacheByCredential(ctx, credential)
	return true
}

type apiKeyIDAuthCacheInvalidator interface {
	InvalidateAuthCacheByAPIKeyID(ctx context.Context, apiKeyID int64) bool
}

// invalidateExhaustedAPIKeyAuthCache 在异步/缓存内容结算发现 API Key 配额已打满时
// 立即逐出认证缓存，避免等待 500ms outbox 或 10 分钟 TTL。
func invalidateExhaustedAPIKeyAuthCache(ctx context.Context, invalidator APIKeyAuthCacheInvalidator, userID, apiKeyID int64) {
	if invalidator == nil {
		return
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	if apiKeyID > 0 {
		if byID, ok := invalidator.(apiKeyIDAuthCacheInvalidator); ok {
			evictCtx, cancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
			evicted := byID.InvalidateAuthCacheByAPIKeyID(evictCtx, apiKeyID)
			cancel()
			if evicted {
				return
			}
		}
	}
	if userID > 0 {
		fallbackCtx, cancel := context.WithTimeout(baseCtx, cacheWriteTimeout)
		invalidator.InvalidateAuthCacheByUserID(fallbackCtx, userID)
		cancel()
	}
}
