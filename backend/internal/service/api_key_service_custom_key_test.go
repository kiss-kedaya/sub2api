//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type customKeyRepoStub struct {
	*apiKeyRepoStub
	exists     bool
	existsErr  error
	createErr  error
	created    []*APIKey
	existsKeys []string
}

func (s *customKeyRepoStub) ExistsByKey(ctx context.Context, key string) (bool, error) {
	s.existsKeys = append(s.existsKeys, key)
	return s.exists, s.existsErr
}

func (s *customKeyRepoStub) Create(ctx context.Context, key *APIKey) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, key)
	return nil
}

type countingCreateAttemptsCache struct {
	*apiKeyCacheStub
	attempts int
}

func (s *countingCreateAttemptsCache) IncrementCreateAttemptCount(ctx context.Context, userID int64) error {
	s.attempts++
	return nil
}

func newCustomKeyService(repo *customKeyRepoStub, cache APIKeyCache, cfg *config.Config) *APIKeyService {
	return &APIKeyService{
		apiKeyRepo: repo,
		userRepo:   &userRepoStub{user: &User{ID: 7}},
		cache:      cache,
		cfg:        cfg,
	}
}

// 已存在的 Key（可能属于他人）必须返回与格式错误完全一致的通用错误，
// 响应体不得出现 API_KEY_EXISTS / "already exists"。
func TestAPIKeyServiceCreate_CustomKeyCollisionReturnsGenericError(t *testing.T) {
	repo := &customKeyRepoStub{apiKeyRepoStub: &apiKeyRepoStub{}, exists: true}
	cache := &countingCreateAttemptsCache{apiKeyCacheStub: &apiKeyCacheStub{}}
	svc := newCustomKeyService(repo, cache, nil)
	custom := "custom-victim-key-9a7f3c1e"

	_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "k", CustomKey: &custom})
	require.Error(t, err)
	require.ErrorIs(t, err, ErrAPIKeyUnavailable)
	require.Equal(t, 1, cache.attempts, "collision should still count towards the custom key rate limit")
	require.Empty(t, repo.created, "a colliding custom key must not be created")

	statusCode, body := infraerrors.ToHTTP(err)
	require.Equal(t, 400, statusCode)
	require.Equal(t, "API_KEY_UNAVAILABLE", body.Reason)
	require.True(t, strings.Contains(strings.ToLower(body.Message), "unable to use this key"))

	raw, marshalErr := json.Marshal(body)
	require.NoError(t, marshalErr)
	require.NotContains(t, string(raw), "API_KEY_EXISTS")
	require.NotContains(t, strings.ToLower(string(raw)), "already exists")
}

// 格式非法、弱密钥与已存在必须返回同一个错误（同 code、同 reason、同 message），
// 客户端无法据此判断 Key 是否存在。
func TestAPIKeyServiceCreate_CustomKeyFailuresAreIndistinguishable(t *testing.T) {
	tests := []struct {
		name   string
		key    string
		exists bool
	}{
		{name: "too short", key: "short-key", exists: false},
		{name: "invalid characters", key: "custom-invalid key-9a7f3c1e", exists: false},
		{name: "too predictable", key: strings.Repeat("a", 24), exists: false},
		{name: "already taken", key: "custom-taken-key-9a7f3c1e", exists: true},
	}

	var first *infraerrors.ApplicationError
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &customKeyRepoStub{apiKeyRepoStub: &apiKeyRepoStub{}, exists: tt.exists}
			svc := newCustomKeyService(repo, nil, nil)
			key := tt.key

			_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "k", CustomKey: &key})
			require.ErrorIs(t, err, ErrAPIKeyUnavailable)
			require.False(t, errors.Is(err, ErrAPIKeyTooShort))
			require.False(t, errors.Is(err, ErrAPIKeyInvalidChars))
			require.False(t, errors.Is(err, ErrAPIKeyTooPredictable))
			require.False(t, errors.Is(err, ErrAPIKeyExists))

			appErr := infraerrors.FromError(err)
			if first == nil {
				first = appErr
				return
			}
			require.Equal(t, first.Code, appErr.Code)
			require.Equal(t, first.Reason, appErr.Reason)
			require.Equal(t, first.Message, appErr.Message)
		})
	}
}

// 正常创建不受影响。
func TestAPIKeyServiceCreate_CustomKeyCreatesNormally(t *testing.T) {
	repo := &customKeyRepoStub{apiKeyRepoStub: &apiKeyRepoStub{}}
	cache := &countingCreateAttemptsCache{apiKeyCacheStub: &apiKeyCacheStub{}}
	svc := newCustomKeyService(repo, cache, &config.Config{})
	custom := "custom-reused-key-4b8d2e6f"

	created, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "k", CustomKey: &custom})
	require.NoError(t, err)
	require.Equal(t, custom, created.Key)
	require.Len(t, repo.created, 1)
	require.Equal(t, custom, repo.created[0].Key)
	require.Zero(t, cache.attempts)
}

// ExistsByKey 与插入之间的唯一约束竞态也必须映射为通用错误。
func TestAPIKeyServiceCreate_CustomKeyInsertConflictReturnsGenericError(t *testing.T) {
	repo := &customKeyRepoStub{
		apiKeyRepoStub: &apiKeyRepoStub{},
		createErr:      ErrAPIKeyExists,
	}
	cache := &countingCreateAttemptsCache{apiKeyCacheStub: &apiKeyCacheStub{}}
	svc := newCustomKeyService(repo, cache, nil)
	custom := "custom-race-key-5c9e1a3b"

	_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "k", CustomKey: &custom})
	require.ErrorIs(t, err, ErrAPIKeyUnavailable)
	require.NotErrorIs(t, err, ErrAPIKeyExists)
	require.Equal(t, 1, cache.attempts)

	_, body := infraerrors.ToHTTP(err)
	require.Equal(t, "API_KEY_UNAVAILABLE", body.Reason)
}

// 系统生成 Key 的逻辑保持不变。
func TestAPIKeyServiceCreate_GeneratedKeyStillWorks(t *testing.T) {
	repo := &customKeyRepoStub{apiKeyRepoStub: &apiKeyRepoStub{}}
	svc := newCustomKeyService(repo, nil, &config.Config{})

	created, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "k"})
	require.NoError(t, err)
	require.NotEmpty(t, created.Key)
	require.Len(t, repo.created, 1)
}
