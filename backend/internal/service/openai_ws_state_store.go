package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	openAIWSResponseAccountCachePrefix          = "openai:response:"
	openAIHTTPResponseOwnerUserPrefix           = "openai:http-response-owner:user:"
	openAIHTTPResponseOwnerKeyPrefix            = "openai:http-response-owner:key:"
	openAIWSStateStoreCleanupInterval           = time.Minute
	openAIWSStateStoreCleanupMaxPerMap          = 512
	openAIWSStateStoreMaxEntriesPerMap          = 65536
	openAIWSStateStoreShrinkMinPeak             = 1024
	openAIWSStateStoreFullCleanupIdleMultiplier = 10
	openAIWSStateStoreRedisTimeout              = 3 * time.Second
)

type openAIWSResponseKey struct {
	groupID    int64
	responseID string
}

type openAIWSSessionKey struct {
	groupID     int64
	sessionHash string
}

type openAIWSAccountBinding struct {
	responseID string
	accountID  int64
	expiresAt  time.Time
}

type openAIHTTPResponseOwnerBinding struct {
	responseID string
	userID     int64
	apiKeyID   int64
	expiresAt  time.Time
}

type openAIWSConnBinding struct {
	responseID string
	connID     string
	expiresAt  time.Time
}

type openAIWSTurnStateBinding struct {
	sessionHash string
	turnState   string
	expiresAt   time.Time
}

type openAIWSSessionConnBinding struct {
	sessionHash string
	connID      string
	expiresAt   time.Time
}

// openAIWSInvalidEncryptedBinding 记录单个 lineage 键（会话级或账号级）下已被上游
// 判定失效的 encrypted_content 摘要及其独立过期时间。
type openAIWSInvalidEncryptedBinding struct {
	digests   map[string]time.Time
	expiresAt time.Time
}

// openAIWSInvalidEncryptedDigestsPerSession 是单个 lineage 键下摘要集合的存储自保护上限。
// 超出后新增摘要被忽略，仅退化为"该项下次仍触发一次上游拒绝后的常规 recovery"，
// 不影响正确性。
const openAIWSInvalidEncryptedDigestsPerSession = 512

// OpenAIWSStateStore 管理 WSv2 的粘连状态。
// - response_id -> account_id 用于续链路由
// - response_id -> conn_id 用于连接内上下文复用
//
// response_id -> account_id 优先走 GatewayCache（Redis），同时维护本地热缓存。
// response_id -> conn_id 仅在本进程内有效。
type OpenAIWSStateStore interface {
	BindResponseAccount(ctx context.Context, groupID int64, responseID string, accountID int64, ttl time.Duration) error
	GetResponseAccount(ctx context.Context, groupID int64, responseID string) (int64, error)
	DeleteResponseAccount(ctx context.Context, groupID int64, responseID string) error
	BindHTTPResponseOwner(ctx context.Context, groupID int64, responseID string, userID, apiKeyID int64, ttl time.Duration) error
	GetHTTPResponseOwner(ctx context.Context, groupID int64, responseID string) (userID, apiKeyID int64, found bool, err error)

	BindResponseConn(responseID, connID string, ttl time.Duration)
	GetResponseConn(responseID string) (string, bool)
	DeleteResponseConn(responseID string)

	BindSessionTurnState(groupID int64, sessionHash, turnState string, ttl time.Duration)
	GetSessionTurnState(groupID int64, sessionHash string) (string, bool)
	DeleteSessionTurnState(groupID int64, sessionHash string)

	BindSessionConn(groupID int64, sessionHash, connID string, ttl time.Duration)
	GetSessionConn(groupID int64, sessionHash string) (string, bool)
	DeleteSessionConn(groupID int64, sessionHash string)

	// invalid_encrypted_content lineage：按会话记录已被上游拒绝的
	// encrypted_content 摘要，后续 turn 进场时仅剥离命中项，避免同一失效
	// 密文随客户端历史反复触发"整包被拒→剥离→重试/重连"。仅进程内有效。
	MarkSessionInvalidEncryptedContent(groupID int64, sessionHash string, digests []string, ttl time.Duration)
	GetSessionInvalidEncryptedContentDigests(groupID int64, sessionHash string) map[string]struct{}
	// HasAnySessionInvalidEncryptedContent 是热路径快速探测：全局无记录时
	// 调用方可跳过会话哈希计算与摘要匹配。
	HasAnySessionInvalidEncryptedContent() bool

	// CleanupExpired 立即全量清理所有过期条目并收缩已清空或大幅回落的底层 map。
	CleanupExpired()
}

type defaultOpenAIWSStateStore struct {
	cache GatewayCache

	responseToAccountMu   sync.RWMutex
	responseToAccount     map[openAIWSResponseKey]openAIWSAccountBinding
	responseToAccountPeak int

	responseOwnerMu    sync.RWMutex
	responseOwners     map[openAIWSResponseKey]openAIHTTPResponseOwnerBinding
	responseOwnersPeak int

	responseToConnMu   sync.RWMutex
	responseToConn     map[string]openAIWSConnBinding
	responseToConnPeak int

	sessionToTurnStateMu   sync.RWMutex
	sessionToTurnState     map[openAIWSSessionKey]openAIWSTurnStateBinding
	sessionToTurnStatePeak int

	sessionToConnMu   sync.RWMutex
	sessionToConn     map[openAIWSSessionKey]openAIWSSessionConnBinding
	sessionToConnPeak int

	sessionInvalidEncryptedMu   sync.RWMutex
	sessionInvalidEncrypted     map[string]openAIWSInvalidEncryptedBinding
	sessionInvalidEncryptedPeak int

	lastCleanupUnixNano atomic.Int64
}

// NewOpenAIWSStateStore 创建默认 WS 状态存储。
func NewOpenAIWSStateStore(cache GatewayCache) OpenAIWSStateStore {
	store := &defaultOpenAIWSStateStore{
		cache:                   cache,
		responseToAccount:       make(map[openAIWSResponseKey]openAIWSAccountBinding),
		responseOwners:          make(map[openAIWSResponseKey]openAIHTTPResponseOwnerBinding),
		responseToConn:          make(map[string]openAIWSConnBinding),
		sessionToTurnState:      make(map[openAIWSSessionKey]openAIWSTurnStateBinding),
		sessionToConn:           make(map[openAIWSSessionKey]openAIWSSessionConnBinding),
		sessionInvalidEncrypted: make(map[string]openAIWSInvalidEncryptedBinding),
	}
	store.lastCleanupUnixNano.Store(time.Now().UnixNano())
	return store
}

type sessionAccountBatchCache interface {
	GetSessionAccountIDs(ctx context.Context, groupID int64, sessionHashes []string) (map[string]int64, error)
	SetSessionAccountIDs(ctx context.Context, groupID int64, entries map[string]int64, ttl time.Duration) error
}

type openAIHTTPResponseLocalBatchBinder interface {
	BindHTTPResponseAccountAndOwnerLocal(groupID int64, responseID string, accountID, userID, apiKeyID int64, ttl time.Duration) func(context.Context) error
}

func (s *defaultOpenAIWSStateStore) BindHTTPResponseOwner(ctx context.Context, groupID int64, responseID string, userID, apiKeyID int64, ttl time.Duration) error {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" || userID <= 0 || apiKeyID <= 0 {
		return nil
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()
	s.storeHTTPResponseOwnerLocal(groupID, id, userID, apiKeyID, time.Now().Add(ttl))

	if s.cache == nil {
		return nil
	}
	cacheCtx, cancel := withOpenAIWSStateStoreRedisTimeout(ctx)
	defer cancel()
	userKey := openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerUserPrefix, id)
	apiKeyKey := openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerKeyPrefix, id)
	if batch, ok := s.cache.(sessionAccountBatchCache); ok {
		return batch.SetSessionAccountIDs(cacheCtx, groupID, map[string]int64{
			userKey:   userID,
			apiKeyKey: apiKeyID,
		}, ttl)
	}
	if err := s.cache.SetSessionAccountID(cacheCtx, groupID, userKey, userID, ttl); err != nil {
		return err
	}
	return s.cache.SetSessionAccountID(cacheCtx, groupID, apiKeyKey, apiKeyID, ttl)
}

func (s *defaultOpenAIWSStateStore) storeHTTPResponseOwnerLocal(groupID int64, id string, userID, apiKeyID int64, expiresAt time.Time) {
	mapKey := openAIWSResponseKey{groupID: groupID, responseID: id}
	s.responseOwnerMu.Lock()
	if existing, exists := s.responseOwners[mapKey]; exists && existing.responseID != "" {
		mapKey.responseID = existing.responseID
	} else {
		if !exists {
			ensureBindingCapacity(s.responseOwners, mapKey, openAIWSStateStoreMaxEntriesPerMap)
		}
		mapKey.responseID = strings.Clone(id)
	}
	s.responseOwners[mapKey] = openAIHTTPResponseOwnerBinding{
		responseID: mapKey.responseID, userID: userID, apiKeyID: apiKeyID, expiresAt: expiresAt,
	}
	if n := len(s.responseOwners); n > s.responseOwnersPeak {
		s.responseOwnersPeak = n
	}
	s.responseOwnerMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) storeResponseAccountLocal(groupID int64, id string, accountID int64, expiresAt time.Time) {
	mapKey := openAIWSResponseKey{groupID: groupID, responseID: id}
	s.responseToAccountMu.Lock()
	if existing, exists := s.responseToAccount[mapKey]; exists && existing.responseID != "" {
		mapKey.responseID = existing.responseID
	} else {
		if !exists {
			ensureBindingCapacity(s.responseToAccount, mapKey, openAIWSStateStoreMaxEntriesPerMap)
		}
		mapKey.responseID = strings.Clone(id)
	}
	s.responseToAccount[mapKey] = openAIWSAccountBinding{
		responseID: mapKey.responseID, accountID: accountID, expiresAt: expiresAt,
	}
	if n := len(s.responseToAccount); n > s.responseToAccountPeak {
		s.responseToAccountPeak = n
	}
	s.responseToAccountMu.Unlock()
}

// BindHTTPResponseAccountAndOwnerLocal updates the in-process response-to-account
// and response-owner maps synchronously and returns a single-RTT Redis persistence
// callback covering all three keys (account + user + apiKey).
func (s *defaultOpenAIWSStateStore) BindHTTPResponseAccountAndOwnerLocal(
	groupID int64,
	responseID string,
	accountID, userID, apiKeyID int64,
	ttl time.Duration,
) func(context.Context) error {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" || accountID <= 0 {
		return nil
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()
	expiresAt := time.Now().Add(ttl)
	s.storeResponseAccountLocal(groupID, id, accountID, expiresAt)
	hasOwner := userID > 0 && apiKeyID > 0
	if hasOwner {
		s.storeHTTPResponseOwnerLocal(groupID, id, userID, apiKeyID, expiresAt)
	}
	if s.cache == nil {
		return nil
	}
	return func(ctx context.Context) error {
		cacheCtx, cancel := withOpenAIWSStateStoreRedisTimeout(ctx)
		defer cancel()
		accountKey := openAIWSResponseAccountCacheKey(id)
		if batch, ok := s.cache.(sessionAccountBatchCache); ok {
			entries := make(map[string]int64, 3)
			entries[accountKey] = accountID
			if hasOwner {
				entries[openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerUserPrefix, id)] = userID
				entries[openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerKeyPrefix, id)] = apiKeyID
			}
			return batch.SetSessionAccountIDs(cacheCtx, groupID, entries, ttl)
		}
		if err := s.cache.SetSessionAccountID(cacheCtx, groupID, accountKey, accountID, ttl); err != nil {
			return err
		}
		if hasOwner {
			if err := s.cache.SetSessionAccountID(cacheCtx, groupID, openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerUserPrefix, id), userID, ttl); err != nil {
				return err
			}
			return s.cache.SetSessionAccountID(cacheCtx, groupID, openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerKeyPrefix, id), apiKeyID, ttl)
		}
		return nil
	}
}

func (s *defaultOpenAIWSStateStore) GetHTTPResponseOwner(ctx context.Context, groupID int64, responseID string) (int64, int64, bool, error) {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" {
		return 0, 0, false, nil
	}
	s.maybeCleanup()

	now := time.Now()
	mapKey := openAIWSResponseKey{groupID: groupID, responseID: id}
	s.responseOwnerMu.RLock()
	if binding, ok := s.responseOwners[mapKey]; ok && now.Before(binding.expiresAt) {
		s.responseOwnerMu.RUnlock()
		return binding.userID, binding.apiKeyID, true, nil
	}
	s.responseOwnerMu.RUnlock()

	if s.cache == nil {
		return 0, 0, false, nil
	}
	cacheCtx, cancel := withOpenAIWSStateStoreRedisTimeout(ctx)
	defer cancel()
	userKey := openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerUserPrefix, id)
	apiKeyKey := openAIHTTPResponseOwnerCacheKey(openAIHTTPResponseOwnerKeyPrefix, id)
	var userID, apiKeyID int64
	if batch, ok := s.cache.(sessionAccountBatchCache); ok {
		values, err := batch.GetSessionAccountIDs(cacheCtx, groupID, []string{userKey, apiKeyKey})
		if err != nil {
			return 0, 0, false, err
		}
		userID = values[userKey]
		apiKeyID = values[apiKeyKey]
		if userID <= 0 || apiKeyID <= 0 {
			return 0, 0, false, nil
		}
	} else {
		var err error
		userID, err = s.cache.GetSessionAccountID(cacheCtx, groupID, userKey)
		if err != nil || userID <= 0 {
			return 0, 0, false, err
		}
		apiKeyID, err = s.cache.GetSessionAccountID(cacheCtx, groupID, apiKeyKey)
		if err != nil || apiKeyID <= 0 {
			return 0, 0, false, err
		}
	}

	s.storeHTTPResponseOwnerLocal(groupID, id, userID, apiKeyID, now.Add(time.Minute))
	return userID, apiKeyID, true, nil
}

func (s *defaultOpenAIWSStateStore) BindResponseAccount(ctx context.Context, groupID int64, responseID string, accountID int64, ttl time.Duration) error {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" || accountID <= 0 {
		return nil
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()

	expiresAt := time.Now().Add(ttl)
	mapKey := openAIWSResponseKey{groupID: groupID, responseID: id}
	s.responseToAccountMu.Lock()
	if existing, exists := s.responseToAccount[mapKey]; exists && existing.responseID != "" {
		mapKey.responseID = existing.responseID
	} else {
		if !exists {
			ensureBindingCapacity(s.responseToAccount, mapKey, openAIWSStateStoreMaxEntriesPerMap)
		}
		mapKey.responseID = strings.Clone(id)
	}
	s.responseToAccount[mapKey] = openAIWSAccountBinding{
		responseID: mapKey.responseID, accountID: accountID, expiresAt: expiresAt,
	}
	if n := len(s.responseToAccount); n > s.responseToAccountPeak {
		s.responseToAccountPeak = n
	}
	s.responseToAccountMu.Unlock()

	if s.cache == nil {
		return nil
	}
	cacheKey := openAIWSResponseAccountCacheKey(id)
	cacheCtx, cancel := withOpenAIWSStateStoreRedisTimeout(ctx)
	defer cancel()
	return s.cache.SetSessionAccountID(cacheCtx, groupID, cacheKey, accountID, ttl)
}

func (s *defaultOpenAIWSStateStore) GetResponseAccount(ctx context.Context, groupID int64, responseID string) (int64, error) {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" {
		return 0, nil
	}
	s.maybeCleanup()

	now := time.Now()
	mapKey := openAIWSResponseKey{groupID: groupID, responseID: id}
	s.responseToAccountMu.RLock()
	if binding, ok := s.responseToAccount[mapKey]; ok {
		if now.Before(binding.expiresAt) {
			accountID := binding.accountID
			s.responseToAccountMu.RUnlock()
			return accountID, nil
		}
	}
	s.responseToAccountMu.RUnlock()

	if s.cache == nil {
		return 0, nil
	}

	cacheKey := openAIWSResponseAccountCacheKey(id)
	cacheCtx, cancel := withOpenAIWSStateStoreRedisTimeout(ctx)
	defer cancel()
	accountID, err := s.cache.GetSessionAccountID(cacheCtx, groupID, cacheKey)
	if err != nil || accountID <= 0 {
		// 缓存读取失败不阻断主流程，按未命中降级。
		return 0, nil
	}
	return accountID, nil
}

func (s *defaultOpenAIWSStateStore) DeleteResponseAccount(ctx context.Context, groupID int64, responseID string) error {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" {
		return nil
	}
	s.responseToAccountMu.Lock()
	delete(s.responseToAccount, openAIWSResponseKey{groupID: groupID, responseID: id})
	if len(s.responseToAccount) == 0 && s.responseToAccountPeak > 0 {
		s.responseToAccount = make(map[openAIWSResponseKey]openAIWSAccountBinding)
		s.responseToAccountPeak = 0
	}
	s.responseToAccountMu.Unlock()

	if s.cache == nil {
		return nil
	}
	cacheCtx, cancel := withOpenAIWSStateStoreRedisTimeout(ctx)
	defer cancel()
	return s.cache.DeleteSessionAccountID(cacheCtx, groupID, openAIWSResponseAccountCacheKey(id))
}

func (s *defaultOpenAIWSStateStore) BindResponseConn(responseID, connID string, ttl time.Duration) {
	id := normalizeOpenAIWSResponseID(responseID)
	conn := strings.TrimSpace(connID)
	if id == "" || conn == "" {
		return
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()

	s.responseToConnMu.Lock()
	existing, exists := s.responseToConn[id]
	var key string
	if exists && existing.responseID != "" {
		key = existing.responseID
	} else {
		if !exists {
			ensureBindingCapacity(s.responseToConn, id, openAIWSStateStoreMaxEntriesPerMap)
		}
		key = strings.Clone(id)
	}
	storedConn := existing.connID
	if !exists || storedConn != conn {
		storedConn = strings.Clone(conn)
	}
	s.responseToConn[key] = openAIWSConnBinding{
		responseID: key,
		connID:     storedConn,
		expiresAt:  time.Now().Add(ttl),
	}
	if n := len(s.responseToConn); n > s.responseToConnPeak {
		s.responseToConnPeak = n
	}
	s.responseToConnMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) GetResponseConn(responseID string) (string, bool) {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" {
		return "", false
	}
	s.maybeCleanup()

	now := time.Now()
	s.responseToConnMu.RLock()
	binding, ok := s.responseToConn[id]
	s.responseToConnMu.RUnlock()
	if !ok || now.After(binding.expiresAt) || strings.TrimSpace(binding.connID) == "" {
		return "", false
	}
	return binding.connID, true
}

func (s *defaultOpenAIWSStateStore) DeleteResponseConn(responseID string) {
	id := normalizeOpenAIWSResponseID(responseID)
	if id == "" {
		return
	}
	s.responseToConnMu.Lock()
	delete(s.responseToConn, id)
	if len(s.responseToConn) == 0 && s.responseToConnPeak > 0 {
		s.responseToConn = make(map[string]openAIWSConnBinding)
		s.responseToConnPeak = 0
	}
	s.responseToConnMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) BindSessionTurnState(groupID int64, sessionHash, turnState string, ttl time.Duration) {
	hash := strings.TrimSpace(sessionHash)
	state := strings.TrimSpace(turnState)
	if hash == "" || state == "" {
		return
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()

	key := openAIWSSessionKey{groupID: groupID, sessionHash: hash}
	s.sessionToTurnStateMu.Lock()
	existing, exists := s.sessionToTurnState[key]
	if exists && existing.sessionHash != "" {
		key.sessionHash = existing.sessionHash
	} else {
		if !exists {
			ensureBindingCapacity(s.sessionToTurnState, key, openAIWSStateStoreMaxEntriesPerMap)
		}
		key.sessionHash = strings.Clone(hash)
	}
	storedState := existing.turnState
	if !exists || storedState != state {
		storedState = strings.Clone(state)
	}
	s.sessionToTurnState[key] = openAIWSTurnStateBinding{
		sessionHash: key.sessionHash,
		turnState:   storedState,
		expiresAt:   time.Now().Add(ttl),
	}
	if n := len(s.sessionToTurnState); n > s.sessionToTurnStatePeak {
		s.sessionToTurnStatePeak = n
	}
	s.sessionToTurnStateMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) GetSessionTurnState(groupID int64, sessionHash string) (string, bool) {
	hash := strings.TrimSpace(sessionHash)
	if hash == "" {
		return "", false
	}
	s.maybeCleanup()

	now := time.Now()
	key := openAIWSSessionKey{groupID: groupID, sessionHash: hash}
	s.sessionToTurnStateMu.RLock()
	binding, ok := s.sessionToTurnState[key]
	s.sessionToTurnStateMu.RUnlock()
	if !ok || now.After(binding.expiresAt) || strings.TrimSpace(binding.turnState) == "" {
		return "", false
	}
	return binding.turnState, true
}

func (s *defaultOpenAIWSStateStore) DeleteSessionTurnState(groupID int64, sessionHash string) {
	hash := strings.TrimSpace(sessionHash)
	if hash == "" {
		return
	}
	s.sessionToTurnStateMu.Lock()
	delete(s.sessionToTurnState, openAIWSSessionKey{groupID: groupID, sessionHash: hash})
	if len(s.sessionToTurnState) == 0 && s.sessionToTurnStatePeak > 0 {
		s.sessionToTurnState = make(map[openAIWSSessionKey]openAIWSTurnStateBinding)
		s.sessionToTurnStatePeak = 0
	}
	s.sessionToTurnStateMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) BindSessionConn(groupID int64, sessionHash, connID string, ttl time.Duration) {
	hash := strings.TrimSpace(sessionHash)
	conn := strings.TrimSpace(connID)
	if hash == "" || conn == "" {
		return
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()

	key := openAIWSSessionKey{groupID: groupID, sessionHash: hash}
	s.sessionToConnMu.Lock()
	existing, exists := s.sessionToConn[key]
	if exists && existing.sessionHash != "" {
		key.sessionHash = existing.sessionHash
	} else {
		if !exists {
			ensureBindingCapacity(s.sessionToConn, key, openAIWSStateStoreMaxEntriesPerMap)
		}
		key.sessionHash = strings.Clone(hash)
	}
	storedConn := existing.connID
	if !exists || storedConn != conn {
		storedConn = strings.Clone(conn)
	}
	s.sessionToConn[key] = openAIWSSessionConnBinding{
		sessionHash: key.sessionHash,
		connID:      storedConn,
		expiresAt:   time.Now().Add(ttl),
	}
	if n := len(s.sessionToConn); n > s.sessionToConnPeak {
		s.sessionToConnPeak = n
	}
	s.sessionToConnMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) GetSessionConn(groupID int64, sessionHash string) (string, bool) {
	hash := strings.TrimSpace(sessionHash)
	if hash == "" {
		return "", false
	}
	s.maybeCleanup()

	now := time.Now()
	key := openAIWSSessionKey{groupID: groupID, sessionHash: hash}
	s.sessionToConnMu.RLock()
	binding, ok := s.sessionToConn[key]
	s.sessionToConnMu.RUnlock()
	if !ok || now.After(binding.expiresAt) || strings.TrimSpace(binding.connID) == "" {
		return "", false
	}
	return binding.connID, true
}

func (s *defaultOpenAIWSStateStore) DeleteSessionConn(groupID int64, sessionHash string) {
	hash := strings.TrimSpace(sessionHash)
	if hash == "" {
		return
	}
	s.sessionToConnMu.Lock()
	delete(s.sessionToConn, openAIWSSessionKey{groupID: groupID, sessionHash: hash})
	if len(s.sessionToConn) == 0 && s.sessionToConnPeak > 0 {
		s.sessionToConn = make(map[openAIWSSessionKey]openAIWSSessionConnBinding)
		s.sessionToConnPeak = 0
	}
	s.sessionToConnMu.Unlock()
}

func (s *defaultOpenAIWSStateStore) MarkSessionInvalidEncryptedContent(groupID int64, sessionHash string, digests []string, ttl time.Duration) {
	key := openAIWSSessionInvalidEncryptedKey(groupID, sessionHash)
	if key == "" || len(digests) == 0 {
		return
	}
	validDigests := make([]string, 0, len(digests))
	for _, digest := range digests {
		if digest = strings.TrimSpace(digest); digest != "" {
			validDigests = append(validDigests, digest)
		}
	}
	if len(validDigests) == 0 {
		return
	}
	ttl = normalizeOpenAIWSTTL(ttl)
	s.maybeCleanup()

	now := time.Now()
	digestExpiry := now.Add(ttl)
	overflowed := 0
	updated := false
	prunedExpired := false
	s.sessionInvalidEncryptedMu.Lock()
	ensureBindingCapacity(s.sessionInvalidEncrypted, key, openAIWSStateStoreMaxEntriesPerMap)
	binding, ok := s.sessionInvalidEncrypted[key]
	if !ok || now.After(binding.expiresAt) || binding.digests == nil {
		binding = openAIWSInvalidEncryptedBinding{digests: make(map[string]time.Time, min(len(validDigests), openAIWSInvalidEncryptedDigestsPerSession))}
		prunedExpired = true
	}
	for _, digest := range validDigests {
		if _, exists := binding.digests[digest]; exists {
			binding.digests[digest] = digestExpiry
			updated = true
			continue
		}
		if len(binding.digests) >= openAIWSInvalidEncryptedDigestsPerSession && !prunedExpired {
			for existing, exp := range binding.digests {
				if now.After(exp) {
					delete(binding.digests, existing)
				}
			}
			prunedExpired = true
		}
		if len(binding.digests) >= openAIWSInvalidEncryptedDigestsPerSession {
			overflowed++
			continue
		}
		binding.digests[digest] = digestExpiry
		updated = true
	}
	if updated && digestExpiry.After(binding.expiresAt) {
		binding.expiresAt = digestExpiry
	}
	s.sessionInvalidEncrypted[key] = binding
	if n := len(s.sessionInvalidEncrypted); n > s.sessionInvalidEncryptedPeak {
		s.sessionInvalidEncryptedPeak = n
	}
	s.sessionInvalidEncryptedMu.Unlock()

	// HasAny/Get 在每个 OpenAI 请求热路径上抢同一把锁，日志 IO 必须在锁外。
	if overflowed > 0 {
		logOpenAIWSModeInfo(
			"invalid_encrypted_lineage_capacity_overflow dropped_digests=%d capacity=%d",
			overflowed,
			openAIWSInvalidEncryptedDigestsPerSession,
		)
	}
}

func (s *defaultOpenAIWSStateStore) GetSessionInvalidEncryptedContentDigests(groupID int64, sessionHash string) map[string]struct{} {
	key := openAIWSSessionInvalidEncryptedKey(groupID, sessionHash)
	if key == "" {
		return nil
	}
	s.maybeCleanup()

	now := time.Now()
	s.sessionInvalidEncryptedMu.RLock()
	defer s.sessionInvalidEncryptedMu.RUnlock()
	binding, ok := s.sessionInvalidEncrypted[key]
	if !ok || now.After(binding.expiresAt) || len(binding.digests) == 0 {
		return nil
	}
	digests := make(map[string]struct{}, len(binding.digests))
	for digest, exp := range binding.digests {
		if !now.After(exp) {
			digests[digest] = struct{}{}
		}
	}
	if len(digests) == 0 {
		return nil
	}
	return digests
}

func (s *defaultOpenAIWSStateStore) HasAnySessionInvalidEncryptedContent() bool {
	s.sessionInvalidEncryptedMu.RLock()
	defer s.sessionInvalidEncryptedMu.RUnlock()
	return len(s.sessionInvalidEncrypted) > 0
}

// CleanupExpired 立即全量清理所有已过期条目并收缩底层 map，释放空闲 bucket 内存。
func (s *defaultOpenAIWSStateStore) CleanupExpired() {
	if s == nil {
		return
	}
	now := time.Now()
	s.lastCleanupUnixNano.Store(now.UnixNano())
	s.cleanupExpiredMaps(now, 0)
}

func (s *defaultOpenAIWSStateStore) maybeCleanup() {
	if s == nil {
		return
	}
	now := time.Now()
	last := time.Unix(0, s.lastCleanupUnixNano.Load())
	elapsed := now.Sub(last)
	if elapsed < openAIWSStateStoreCleanupInterval {
		return
	}
	if !s.lastCleanupUnixNano.CompareAndSwap(last.UnixNano(), now.UnixNano()) {
		return
	}

	maxScan := openAIWSStateStoreCleanupMaxPerMap
	if elapsed >= openAIWSStateStoreFullCleanupIdleMultiplier*openAIWSStateStoreCleanupInterval {
		// 长时间无流量后的首次访问直接全量清理并收缩，避免陈旧大 map 长期驻留。
		maxScan = 0
	}
	s.cleanupExpiredMaps(now, maxScan)
}

func (s *defaultOpenAIWSStateStore) cleanupExpiredMaps(now time.Time, maxScan int) {
	// 增量限额清理，避免高规模下一次性全量扫描导致长时间阻塞；
	// 当 maxScan <= 0 时执行全量清理并收缩底层 map。
	s.responseToAccountMu.Lock()
	s.responseToAccount = cleanupExpiredBindingsLocked(
		s.responseToAccount,
		&s.responseToAccountPeak,
		now,
		cleanupScanLimit(len(s.responseToAccount), maxScan),
		func(b openAIWSAccountBinding, t time.Time) bool { return t.After(b.expiresAt) },
	)
	s.responseToAccountMu.Unlock()

	s.responseOwnerMu.Lock()
	s.responseOwners = cleanupExpiredBindingsLocked(
		s.responseOwners,
		&s.responseOwnersPeak,
		now,
		cleanupScanLimit(len(s.responseOwners), maxScan),
		func(b openAIHTTPResponseOwnerBinding, t time.Time) bool { return t.After(b.expiresAt) },
	)
	s.responseOwnerMu.Unlock()

	s.responseToConnMu.Lock()
	s.responseToConn = cleanupExpiredBindingsLocked(
		s.responseToConn,
		&s.responseToConnPeak,
		now,
		cleanupScanLimit(len(s.responseToConn), maxScan),
		func(b openAIWSConnBinding, t time.Time) bool { return t.After(b.expiresAt) },
	)
	s.responseToConnMu.Unlock()

	s.sessionToTurnStateMu.Lock()
	s.sessionToTurnState = cleanupExpiredBindingsLocked(
		s.sessionToTurnState,
		&s.sessionToTurnStatePeak,
		now,
		cleanupScanLimit(len(s.sessionToTurnState), maxScan),
		func(b openAIWSTurnStateBinding, t time.Time) bool { return t.After(b.expiresAt) },
	)
	s.sessionToTurnStateMu.Unlock()

	s.sessionToConnMu.Lock()
	s.sessionToConn = cleanupExpiredBindingsLocked(
		s.sessionToConn,
		&s.sessionToConnPeak,
		now,
		cleanupScanLimit(len(s.sessionToConn), maxScan),
		func(b openAIWSSessionConnBinding, t time.Time) bool { return t.After(b.expiresAt) },
	)
	s.sessionToConnMu.Unlock()

	s.sessionInvalidEncryptedMu.Lock()
	if n := len(s.sessionInvalidEncrypted); n > s.sessionInvalidEncryptedPeak {
		s.sessionInvalidEncryptedPeak = n
	}
	cleanupExpiredInvalidEncryptedBindings(
		s.sessionInvalidEncrypted,
		now,
		cleanupScanLimit(len(s.sessionInvalidEncrypted), maxScan),
	)
	s.sessionInvalidEncrypted = maybeShrinkBindingMapLocked(s.sessionInvalidEncrypted, &s.sessionInvalidEncryptedPeak)
	s.sessionInvalidEncryptedMu.Unlock()
}

func cleanupExpiredInvalidEncryptedBindings(bindings map[string]openAIWSInvalidEncryptedBinding, now time.Time, maxScan int) {
	if len(bindings) == 0 {
		return
	}
	scanned := 0
	for key, binding := range bindings {
		if now.After(binding.expiresAt) {
			delete(bindings, key)
		} else {
			for digest, exp := range binding.digests {
				if now.After(exp) {
					delete(binding.digests, digest)
				}
			}
			if len(binding.digests) == 0 {
				delete(bindings, key)
			}
		}
		scanned++
		if maxScan > 0 && scanned >= maxScan {
			break
		}
	}
}

func cleanupScanLimit(mapLen, baseMaxScan int) int {
	if baseMaxScan <= 0 {
		return 0
	}
	if scaled := mapLen / 16; scaled > baseMaxScan {
		return scaled
	}
	return baseMaxScan
}

func cleanupExpiredBindingsLocked[K comparable, V any](
	bindings map[K]V,
	peak *int,
	now time.Time,
	maxScan int,
	isExpired func(V, time.Time) bool,
) map[K]V {
	if n := len(bindings); n > *peak {
		*peak = n
	}
	if len(bindings) == 0 {
		if *peak > 0 {
			*peak = 0
			return make(map[K]V)
		}
		return bindings
	}
	scanned := 0
	for key, binding := range bindings {
		if isExpired(binding, now) {
			delete(bindings, key)
		}
		scanned++
		if maxScan > 0 && scanned >= maxScan {
			break
		}
	}
	return maybeShrinkBindingMapLocked(bindings, peak)
}

func maybeShrinkBindingMapLocked[K comparable, V any](bindings map[K]V, peak *int) map[K]V {
	remaining := len(bindings)
	if remaining == 0 {
		if *peak > 0 {
			*peak = 0
			return make(map[K]V)
		}
		return bindings
	}
	if *peak >= openAIWSStateStoreShrinkMinPeak && remaining <= *peak/4 {
		shrunk := make(map[K]V, remaining)
		for key, binding := range bindings {
			shrunk[key] = binding
		}
		*peak = remaining
		return shrunk
	}
	return bindings
}

func ensureBindingCapacity[K comparable, T any](bindings map[K]T, incomingKey K, maxEntries int) {
	if len(bindings) < maxEntries || maxEntries <= 0 {
		return
	}
	if _, exists := bindings[incomingKey]; exists {
		return
	}
	// 固定上限保护：淘汰任意一项，优先保证内存有界。
	for key := range bindings {
		delete(bindings, key)
		return
	}
}

func normalizeOpenAIWSResponseID(responseID string) string {
	return strings.TrimSpace(responseID)
}

func openAIWSResponseAccountCacheKey(responseID string) string {
	sum := sha256.Sum256([]byte(responseID))
	return openAIWSResponseAccountCachePrefix + hex.EncodeToString(sum[:])
}

func openAIHTTPResponseOwnerCacheKey(prefix, responseID string) string {
	sum := sha256.Sum256([]byte(responseID))
	return prefix + hex.EncodeToString(sum[:])
}

func normalizeOpenAIWSTTL(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return time.Hour
	}
	return ttl
}

func openAIWSSessionInvalidEncryptedKey(groupID int64, sessionHash string) string {
	hash := strings.TrimSpace(sessionHash)
	if hash == "" {
		return ""
	}
	return strconv.FormatInt(groupID, 10) + ":" + hash
}

func withOpenAIWSStateStoreRedisTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, openAIWSStateStoreRedisTimeout)
}
