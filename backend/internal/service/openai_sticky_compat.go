package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/cespare/xxhash/v2"
	"github.com/gin-gonic/gin"
)

type openAILegacySessionHashContextKey struct{}

var openAILegacySessionHashKey = openAILegacySessionHashContextKey{}

var (
	openAIStickyLegacyReadFallbackTotal atomic.Int64
	openAIStickyLegacyReadFallbackHit   atomic.Int64
	openAIStickyLegacyDualWriteTotal    atomic.Int64
)

func openAIStickyCompatStats() (legacyReadFallbackTotal, legacyReadFallbackHit, legacyDualWriteTotal int64) {
	return openAIStickyLegacyReadFallbackTotal.Load(),
		openAIStickyLegacyReadFallbackHit.Load(),
		openAIStickyLegacyDualWriteTotal.Load()
}

// DeriveSessionHashFromSeed computes the current-format sticky-session hash
// from an arbitrary seed string.
func DeriveSessionHashFromSeed(seed string) string {
	currentHash, _ := deriveOpenAISessionHashes(seed)
	return currentHash
}

func deriveOpenAISessionHashes(sessionID string) (currentHash string, legacyHash string) {
	normalized := strings.TrimSpace(sessionID)
	if normalized == "" {
		return "", ""
	}

	currentHash = fmt.Sprintf("%016x", xxhash.Sum64String(normalized))
	sum := sha256.Sum256(unsafe.Slice(unsafe.StringData(normalized), len(normalized)))
	legacyHash = hex.EncodeToString(sum[:])
	return currentHash, legacyHash
}

func withOpenAILegacySessionHash(ctx context.Context, legacyHash string) context.Context {
	if ctx == nil {
		return nil
	}
	trimmed := strings.TrimSpace(legacyHash)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, openAILegacySessionHashKey, trimmed)
}

func openAILegacySessionHashFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(openAILegacySessionHashKey).(string)
	return strings.TrimSpace(value)
}

func attachOpenAILegacySessionHashToGin(c *gin.Context, legacyHash string) {
	if c == nil || c.Request == nil {
		return
	}
	c.Request = c.Request.WithContext(withOpenAILegacySessionHash(c.Request.Context(), legacyHash))
}

func (s *OpenAIGatewayService) openAISessionHashReadOldFallbackEnabled() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	return s.cfg.Gateway.OpenAIWS.SessionHashReadOldFallback
}

func (s *OpenAIGatewayService) openAISessionHashDualWriteOldEnabled() bool {
	if s == nil || s.cfg == nil {
		return true
	}
	return s.cfg.Gateway.OpenAIWS.SessionHashDualWriteOld
}

func (s *OpenAIGatewayService) openAISessionCacheKey(sessionHash string) string {
	normalized := strings.TrimSpace(sessionHash)
	if normalized == "" {
		return ""
	}
	return "openai:" + normalized
}

func (s *OpenAIGatewayService) openAILegacySessionCacheKey(ctx context.Context, sessionHash string) string {
	legacyHash := openAILegacySessionHashFromContext(ctx)
	if legacyHash == "" {
		return ""
	}
	legacyKey := "openai:" + legacyHash
	if legacyKey == s.openAISessionCacheKey(sessionHash) {
		return ""
	}
	return legacyKey
}

func (s *OpenAIGatewayService) openAIStickyLegacyTTL(ttl time.Duration) time.Duration {
	legacyTTL := ttl
	if legacyTTL <= 0 {
		legacyTTL = openaiStickySessionTTL
	}
	if legacyTTL > 10*time.Minute {
		return 10 * time.Minute
	}
	return legacyTTL
}

func (s *OpenAIGatewayService) openAIStickySessionReadKeys(ctx context.Context, sessionHash string) (primaryKey string, legacyKey string) {
	primaryKey = s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return "", ""
	}
	if s.openAISessionHashReadOldFallbackEnabled() {
		legacyKey = s.openAILegacySessionCacheKey(ctx, sessionHash)
	}
	return primaryKey, legacyKey
}

func (s *OpenAIGatewayService) prefetchStickyAndFailedForKey(ctx context.Context, apiKey *APIKey, sessionHash string) {
	if s == nil || s.cache == nil || apiKey == nil {
		return
	}
	candidateGroupIDs := apiKey.CandidateGroupIDs()
	var sessionKeys []string
	primaryKey, legacyKey := s.openAIStickySessionReadKeys(ctx, sessionHash)
	if primaryKey != "" {
		sessionKeys = append(sessionKeys, primaryKey)
		if legacyKey != "" {
			sessionKeys = append(sessionKeys, legacyKey)
		}
	}
	if len(sessionKeys) == 0 && len(candidateGroupIDs) == 0 {
		return
	}
	_, _, _ = prefetchStickyAndFailedAccounts(ctx, s.cache, derefGroupID(apiKey.GroupID), sessionKeys, candidateGroupIDs)
}

func (s *OpenAIGatewayService) getStickySessionAccountID(ctx context.Context, groupID *int64, sessionHash string) (int64, error) {
	if s == nil || s.cache == nil {
		return 0, nil
	}

	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return 0, nil
	}
	gid := derefGroupID(groupID)
	readOldFallback := s.openAISessionHashReadOldFallbackEnabled()
	legacyKey := ""
	if readOldFallback {
		legacyKey = s.openAILegacySessionCacheKey(ctx, sessionHash)
	}

	if cachedPrimary, ok := lookupPrefetchedStickyAccount(ctx, gid, primaryKey); ok {
		if cachedPrimary > 0 {
			return cachedPrimary, nil
		}
		if legacyKey == "" {
			return 0, ErrStickySessionNotFound
		}
		if cachedLegacy, legacyOK := lookupPrefetchedStickyAccount(ctx, gid, legacyKey); legacyOK {
			openAIStickyLegacyReadFallbackTotal.Add(1)
			if cachedLegacy > 0 {
				openAIStickyLegacyReadFallbackHit.Add(1)
				return cachedLegacy, nil
			}
			return 0, ErrStickySessionNotFound
		}
	}

	// Pipeline primary + legacy sticky lookup into one MGET RTT when both are
	// enabled and the cache supports batch reads.
	if legacyKey != "" {
		if batch, ok := s.cache.(sessionAccountBatchCache); ok {
			values, err := batch.GetSessionAccountIDs(ctx, gid, []string{primaryKey, legacyKey})
			if err == nil {
				primaryID := values[primaryKey]
				legacyID := values[legacyKey]
				setPrefetchedStickyAccount(ctx, gid, primaryKey, primaryID)
				setPrefetchedStickyAccount(ctx, gid, legacyKey, legacyID)
				if primaryID > 0 {
					return primaryID, nil
				}
				openAIStickyLegacyReadFallbackTotal.Add(1)
				if legacyID > 0 {
					openAIStickyLegacyReadFallbackHit.Add(1)
					return legacyID, nil
				}
				return 0, ErrStickySessionNotFound
			}
		}
	}

	accountID, err := s.cache.GetSessionAccountID(ctx, gid, primaryKey)
	if err == nil && accountID > 0 {
		setPrefetchedStickyAccount(ctx, gid, primaryKey, accountID)
		return accountID, nil
	}
	if !readOldFallback || legacyKey == "" {
		if errors.Is(err, ErrStickySessionNotFound) {
			setPrefetchedStickyAccount(ctx, gid, primaryKey, 0)
		}
		return accountID, err
	}

	openAIStickyLegacyReadFallbackTotal.Add(1)
	legacyAccountID, legacyErr := s.cache.GetSessionAccountID(ctx, gid, legacyKey)
	if legacyErr == nil && legacyAccountID > 0 {
		setPrefetchedStickyAccount(ctx, gid, primaryKey, 0)
		setPrefetchedStickyAccount(ctx, gid, legacyKey, legacyAccountID)
		openAIStickyLegacyReadFallbackHit.Add(1)
		return legacyAccountID, nil
	}
	if errors.Is(err, ErrStickySessionNotFound) && errors.Is(legacyErr, ErrStickySessionNotFound) {
		setPrefetchedStickyAccount(ctx, gid, primaryKey, 0)
		setPrefetchedStickyAccount(ctx, gid, legacyKey, 0)
	}
	return accountID, err
}

func (s *OpenAIGatewayService) setStickySessionAccountID(ctx context.Context, groupID *int64, sessionHash string, accountID int64, ttl time.Duration) error {
	if s == nil || s.cache == nil || accountID <= 0 {
		return nil
	}
	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return nil
	}
	gid := derefGroupID(groupID)
	setPrefetchedStickyAccount(ctx, gid, primaryKey, accountID)

	dualWrite := s.openAISessionHashDualWriteOldEnabled()
	legacyKey := ""
	var legacyTTL time.Duration
	if dualWrite {
		legacyKey = s.openAILegacySessionCacheKey(ctx, sessionHash)
		if legacyKey != "" {
			legacyTTL = s.openAIStickyLegacyTTL(ttl)
			setPrefetchedStickyAccount(ctx, gid, legacyKey, accountID)
		}
	}

	return s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, stickySessionShardKey(gid, primaryKey), "openai_set_sticky_session", func(writeCtx context.Context) error {
		if legacyKey != "" {
			if batch, ok := s.cache.(gatewayStickySessionBatchWriteCache); ok {
				if err := batch.SetSessionAccountIDsWithTTLs(writeCtx, gid, []GatewaySessionTTLBinding{
					{SessionHash: primaryKey, AccountID: accountID, TTL: ttl},
					{SessionHash: legacyKey, AccountID: accountID, TTL: legacyTTL},
				}); err != nil {
					return err
				}
				openAIStickyLegacyDualWriteTotal.Add(1)
				return nil
			}
		}
		if err := s.cache.SetSessionAccountID(writeCtx, gid, primaryKey, accountID, ttl); err != nil {
			return err
		}
		if legacyKey == "" {
			return nil
		}
		if err := s.cache.SetSessionAccountID(writeCtx, gid, legacyKey, accountID, legacyTTL); err != nil {
			return err
		}
		openAIStickyLegacyDualWriteTotal.Add(1)
		return nil
	})
}

func (s *OpenAIGatewayService) refreshStickySessionTTL(ctx context.Context, groupID *int64, sessionHash string, ttl time.Duration) error {
	if s == nil || s.cache == nil {
		return nil
	}
	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return nil
	}
	gid := derefGroupID(groupID)
	legacyKey := ""
	var legacyTTL time.Duration
	if s.openAISessionHashReadOldFallbackEnabled() || s.openAISessionHashDualWriteOldEnabled() {
		legacyKey = s.openAILegacySessionCacheKey(ctx, sessionHash)
		if legacyKey != "" {
			legacyTTL = s.openAIStickyLegacyTTL(ttl)
		}
	}

	return s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, stickySessionShardKey(gid, primaryKey), "openai_refresh_sticky_ttl", func(writeCtx context.Context) error {
		if legacyKey != "" {
			if batch, ok := s.cache.(gatewayStickySessionBatchWriteCache); ok {
				return batch.RefreshSessionTTLs(writeCtx, gid, []GatewaySessionTTLRefresh{
					{SessionHash: primaryKey, TTL: ttl},
					{SessionHash: legacyKey, TTL: legacyTTL},
				})
			}
		}
		err := s.cache.RefreshSessionTTL(writeCtx, gid, primaryKey, ttl)
		if legacyKey != "" {
			_ = s.cache.RefreshSessionTTL(writeCtx, gid, legacyKey, legacyTTL)
		}
		return err
	})
}

func (s *OpenAIGatewayService) deleteStickySessionAccountID(ctx context.Context, groupID *int64, sessionHash string) error {
	if s == nil || s.cache == nil {
		return nil
	}
	primaryKey := s.openAISessionCacheKey(sessionHash)
	if primaryKey == "" {
		return nil
	}
	gid := derefGroupID(groupID)
	legacyKey := ""
	if s.openAISessionHashReadOldFallbackEnabled() || s.openAISessionHashDualWriteOldEnabled() {
		legacyKey = s.openAILegacySessionCacheKey(ctx, sessionHash)
	}
	if legacyKey != "" {
		invalidatePrefetchedStickyKeys(ctx, gid, primaryKey, legacyKey)
	} else {
		invalidatePrefetchedStickyKeys(ctx, gid, primaryKey)
	}

	return s.asyncSessionWrites.DispatchOrSyncKeyed(ctx, stickySessionShardKey(gid, primaryKey), "openai_delete_sticky_session", func(writeCtx context.Context) error {
		if legacyKey != "" {
			if batch, ok := s.cache.(gatewayStickySessionBatchWriteCache); ok {
				return batch.DeleteSessionAccountIDs(writeCtx, gid, []string{primaryKey, legacyKey})
			}
		}
		err := s.cache.DeleteSessionAccountID(writeCtx, gid, primaryKey)
		if legacyKey != "" {
			_ = s.cache.DeleteSessionAccountID(writeCtx, gid, legacyKey)
		}
		return err
	})
}
