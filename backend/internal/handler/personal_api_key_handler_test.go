//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubPersonalKeyRepoHandler struct {
	byUser map[int64]*service.UserPersonalAPIKey
}

func (r *stubPersonalKeyRepoHandler) GetByUserID(_ context.Context, userID int64) (*service.UserPersonalAPIKey, error) {
	item, ok := r.byUser[userID]
	if !ok {
		return nil, service.ErrUserPersonalAPIKeyNotFound
	}
	cp := *item
	return &cp, nil
}
func (r *stubPersonalKeyRepoHandler) GetByHash(_ context.Context, keyHash string) (*service.UserPersonalAPIKey, error) {
	for _, item := range r.byUser {
		if item.KeyHash == keyHash {
			cp := *item
			return &cp, nil
		}
	}
	return nil, service.ErrUserPersonalAPIKeyNotFound
}
func (r *stubPersonalKeyRepoHandler) Upsert(_ context.Context, key *service.UserPersonalAPIKey) (bool, error) {
	_, existed := r.byUser[key.UserID]
	cp := *key
	r.byUser[key.UserID] = &cp
	return existed, nil
}
func (r *stubPersonalKeyRepoHandler) UpdatePermissions(_ context.Context, userID int64, allowAPIKeyWrite bool, updatedAt time.Time) (*service.UserPersonalAPIKey, error) {
	item, ok := r.byUser[userID]
	if !ok {
		return nil, service.ErrUserPersonalAPIKeyNotFound
	}
	item.AllowAPIKeyWrite = allowAPIKeyWrite
	item.UpdatedAt = updatedAt.UTC()
	cp := *item
	return &cp, nil
}
func (r *stubPersonalKeyRepoHandler) DeleteByUserID(_ context.Context, userID int64) (bool, error) {
	_, existed := r.byUser[userID]
	delete(r.byUser, userID)
	return existed, nil
}
func (r *stubPersonalKeyRepoHandler) TouchLastUsed(_ context.Context, _ int64, _, _ string, _ time.Time) error {
	return nil
}

func newPersonalAPIKeyTestRouter(h *APIKeyHandler, userID int64) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID})
		c.Next()
	})
	r.GET("/api/v1/user/personal-api-key", h.GetPersonalAPIKey)
	r.POST("/api/v1/user/personal-api-key", h.CreateOrRegeneratePersonalAPIKey)
	r.PUT("/api/v1/user/personal-api-key", h.UpdatePersonalAPIKeyPermissions)
	r.DELETE("/api/v1/user/personal-api-key", h.DeletePersonalAPIKey)
	return r
}

func TestPersonalAPIKeyHandler_FailClosedWithoutVerificationService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubPersonalKeyRepoHandler{byUser: map[int64]*service.UserPersonalAPIKey{}}
	personalSvc := service.NewUserPersonalAPIKeyService(repo, nil)
	h := NewAPIKeyHandler(nil, nil)
	h.SetPersonalAPIKeyService(personalSvc)
	// 未注入 verificationService 必须 fail-closed 返回 503，严禁静默绕过身份校验。

	r := newPersonalAPIKeyTestRouter(h, 88)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Empty(t, repo.byUser)
}

func TestPersonalAPIKeyHandler_CreateRegenerateDelete_WithStrictVerification(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubPersonalKeyRepoHandler{byUser: map[int64]*service.UserPersonalAPIKey{}}
	personalSvc := service.NewUserPersonalAPIKeyService(repo, nil)

	user := &service.User{ID: 88, Email: "ops@example.com", Status: service.StatusActive, SignupSource: "email"}
	require.NoError(t, user.SetPassword("my-secret-pass"))
	verifySvc := service.NewAPIKeyVerificationService(
		&handlerVerifyUserRepo{user: user},
		nil,
		nil,
		nil,
		nil,
		newHandlerVerifyStore(),
	)

	h := NewAPIKeyHandler(nil, nil)
	h.SetPersonalAPIKeyService(personalSvc)
	h.SetVerificationService(verifySvc)
	r := newPersonalAPIKeyTestRouter(h, 88)

	// 1. 初始查询不存在。
	w0 := httptest.NewRecorder()
	r.ServeHTTP(w0, httptest.NewRequest(http.MethodGet, "/api/v1/user/personal-api-key", nil))
	require.Equal(t, http.StatusOK, w0.Code)
	require.Equal(t, "no-store", w0.Header().Get("Cache-Control"))
	require.Contains(t, w0.Body.String(), `"exists":false`)

	// 2. 有密码因子但未传 verification，即使无 2FA 也必须被 VerifyStrict 拒绝（400 VERIFY_REQUIRED）。
	wNoVerify := httptest.NewRecorder()
	r.ServeHTTP(wNoVerify, httptest.NewRequest(http.MethodPost, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusBadRequest, wNoVerify.Code)
	require.Equal(t, "VERIFY_REQUIRED", handlerVerificationErrorReason(t, wNoVerify))

	// 3. 带正确密码首次生成：默认 allow_api_key_write=false，返回一次明文 key，regenerated=false。
	validBody := `{"verification":{"method":"password","password":"my-secret-pass"}}`
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, "/api/v1/user/personal-api-key", bytes.NewBufferString(validBody)))
	require.Equal(t, http.StatusOK, w1.Code)
	require.Equal(t, "no-store", w1.Header().Get("Cache-Control"))
	var createResp struct {
		Code int `json:"code"`
		Data struct {
			Key         string                           `json:"key"`
			Regenerated bool                             `json:"regenerated"`
			Status      service.UserPersonalAPIKeyStatus `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &createResp))
	require.True(t, service.IsUserPersonalAPIKeyFormat(createResp.Data.Key))
	require.False(t, createResp.Data.Regenerated)
	require.True(t, createResp.Data.Status.Exists)
	require.False(t, createResp.Data.Status.AllowAPIKeyWrite)
	require.NotEqual(t, createResp.Data.Key, createResp.Data.Status.KeyPrefix)

	// 4. 再次 GET 不含明文，且 allow_api_key_write=false。
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "/api/v1/user/personal-api-key", nil))
	require.Equal(t, http.StatusOK, wGet.Code)
	require.NotContains(t, wGet.Body.String(), createResp.Data.Key)
	require.Contains(t, wGet.Body.String(), createResp.Data.Status.KeyPrefix)
	require.Contains(t, wGet.Body.String(), `"allow_api_key_write":false`)

	// 4.1 PUT 原地提权（false -> true）：缺字段 400、不带验证 400 VERIFY_REQUIRED、带密码通过且不换 Key。
	wBadPut := httptest.NewRecorder()
	r.ServeHTTP(wBadPut, httptest.NewRequest(http.MethodPut, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusBadRequest, wBadPut.Code)

	wEscNoVerify := httptest.NewRecorder()
	r.ServeHTTP(wEscNoVerify, httptest.NewRequest(http.MethodPut, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{"allow_api_key_write":true}`)))
	require.Equal(t, http.StatusBadRequest, wEscNoVerify.Code)
	require.Equal(t, "VERIFY_REQUIRED", handlerVerificationErrorReason(t, wEscNoVerify))

	wEscOK := httptest.NewRecorder()
	r.ServeHTTP(wEscOK, httptest.NewRequest(http.MethodPut, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{"allow_api_key_write":true,"verification":{"method":"password","password":"my-secret-pass"}}`)))
	require.Equal(t, http.StatusOK, wEscOK.Code)
	require.Contains(t, wEscOK.Body.String(), `"allow_api_key_write":true`)
	require.Contains(t, wEscOK.Body.String(), createResp.Data.Status.KeyPrefix)

	// 4.2 已是 true 时重复传 true 属幂等无写库，无需再验；降权（true -> false）直接放行立即收回。
	wNoop := httptest.NewRecorder()
	r.ServeHTTP(wNoop, httptest.NewRequest(http.MethodPut, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{"allow_api_key_write":true}`)))
	require.Equal(t, http.StatusOK, wNoop.Code)
	require.Contains(t, wNoop.Body.String(), `"allow_api_key_write":true`)

	wDowngrade := httptest.NewRecorder()
	r.ServeHTTP(wDowngrade, httptest.NewRequest(http.MethodPut, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{"allow_api_key_write":false}`)))
	require.Equal(t, http.StatusOK, wDowngrade.Code)
	require.Contains(t, wDowngrade.Body.String(), `"allow_api_key_write":false`)

	// 5. 再次 POST 并显式传 allow_api_key_write=true：标记 regenerated=true、生成不同明文且带写权限。
	regenWithWriteBody := `{"allow_api_key_write":true,"verification":{"method":"password","password":"my-secret-pass"}}`
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, "/api/v1/user/personal-api-key", bytes.NewBufferString(regenWithWriteBody)))
	require.Equal(t, http.StatusOK, w2.Code)
	var regenResp struct {
		Data struct {
			Key         string                           `json:"key"`
			Regenerated bool                             `json:"regenerated"`
			Status      service.UserPersonalAPIKeyStatus `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &regenResp))
	require.True(t, regenResp.Data.Regenerated)
	require.True(t, regenResp.Data.Status.AllowAPIKeyWrite)
	require.NotEqual(t, createResp.Data.Key, regenResp.Data.Key)

	// 6. DELETE 后状态回到 exists=false，再调 PUT 返回 404。
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, httptest.NewRequest(http.MethodDelete, "/api/v1/user/personal-api-key", nil))
	require.Equal(t, http.StatusOK, wDel.Code)
	require.Contains(t, wDel.Body.String(), `"deleted":true`)

	wPutMissing := httptest.NewRecorder()
	r.ServeHTTP(wPutMissing, httptest.NewRequest(http.MethodPut, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{"allow_api_key_write":false}`)))
	require.Equal(t, http.StatusNotFound, wPutMissing.Code)

	wAfter := httptest.NewRecorder()
	r.ServeHTTP(wAfter, httptest.NewRequest(http.MethodGet, "/api/v1/user/personal-api-key", nil))
	require.Equal(t, http.StatusOK, wAfter.Code)
	require.Contains(t, wAfter.Body.String(), `"exists":false`)
}

func TestPersonalAPIKeyHandler_ZeroFactorOAuthUserAllowedWithoutPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubPersonalKeyRepoHandler{byUser: map[int64]*service.UserPersonalAPIKey{}}
	personalSvc := service.NewUserPersonalAPIKeyService(repo, nil)

	// 纯第三方 OAuth 账号（无本地密码绑定记录、未开 TOTP、无 Passkey）允许免校验载荷创建。
	oauthUser := &service.User{ID: 99, Email: "gh@example.com", Status: service.StatusActive, SignupSource: "github"}
	require.NoError(t, oauthUser.SetPassword("random-oauth-generated"))
	verifySvc := service.NewAPIKeyVerificationService(
		&handlerVerifyUserRepo{user: oauthUser},
		nil,
		nil,
		nil,
		nil,
		newHandlerVerifyStore(),
	)

	h := NewAPIKeyHandler(nil, nil)
	h.SetPersonalAPIKeyService(personalSvc)
	h.SetVerificationService(verifySvc)
	r := newPersonalAPIKeyTestRouter(h, 99)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/user/personal-api-key", bytes.NewBufferString(`{}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"key":"uak_`)
}

func TestKeyVerificationGuard_PersonalAPIKeyForbidden(t *testing.T) {
	gin.SetMode(gin.TestMode)
	teamID := int64(500)
	keys := &handlerSecretRepo{keys: map[int64]*service.APIKey{
		1: {ID: 1, UserID: 88, KeyPrefix: "sk-owner", Status: service.StatusAPIKeyActive},
		2: {ID: 2, UserID: 99, KeyPrefix: "sk-other", Status: service.StatusAPIKeyActive},
		3: {ID: 3, UserID: 88, TeamID: &teamID, KeyPrefix: "sk-team", Status: service.StatusAPIKeyActive},
	}}
	verifySvc := service.NewAPIKeyVerificationService(nil, keys, nil, nil, nil, nil)
	h := NewAPIKeyHandler(nil, nil)
	h.SetVerificationService(verifySvc)

	newCtx := func(method, target string, allowWrite bool) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, target, strings.NewReader(`{}`))
		c.Set("auth_method", service.AuditAuthMethodUserAPIKey)
		if allowWrite {
			c.Set(middleware2.ContextKeyPersonalAPIKeyAllowWrite, true)
		}
		return c
	}

	// 1. 只读个人接口密钥（未开启 allow_api_key_write）：创建与轮换一律 403 拒绝。
	cCreate := newCtx(http.MethodPost, "/api/v1/keys", false)
	_, err := h.keyVerificationGuard(cCreate, 88, 0, nil)
	require.Error(t, err)
	require.Equal(t, "PERSONAL_API_KEY_FORBIDDEN", infraerrors.Reason(err))
	require.False(t, cCreate.GetBool(service.ApiKeyVerificationGuardPassedKey))

	cOwn := newCtx(http.MethodPut, "/api/v1/keys/1", false)
	_, err = h.keyVerificationGuard(cOwn, 88, 1, nil)
	require.Error(t, err)
	require.Equal(t, "PERSONAL_API_KEY_FORBIDDEN", infraerrors.Reason(err))
	require.False(t, cOwn.GetBool(service.ApiKeyVerificationGuardPassedKey))

	cForeign := newCtx(http.MethodPut, "/api/v1/keys/2", false)
	_, err = h.keyVerificationGuard(cForeign, 88, 2, nil)
	require.Error(t, err)
	require.Equal(t, "PERSONAL_API_KEY_FORBIDDEN", infraerrors.Reason(err))
	require.False(t, cForeign.GetBool(service.ApiKeyVerificationGuardPassedKey))

	// 2. 开启了 allow_api_key_write 的个人接口密钥：放行创建与本人个人 Key，但仍严拒他人 Key 与团队 Key。
	cCreateAllowed := newCtx(http.MethodPost, "/api/v1/keys", true)
	method, err := h.keyVerificationGuard(cCreateAllowed, 88, 0, nil)
	require.NoError(t, err)
	require.Equal(t, service.AuditAuthMethodUserAPIKey, method)
	require.True(t, cCreateAllowed.GetBool(service.ApiKeyVerificationGuardPassedKey))

	cOwnAllowed := newCtx(http.MethodPut, "/api/v1/keys/1", true)
	method, err = h.keyVerificationGuard(cOwnAllowed, 88, 1, nil)
	require.NoError(t, err)
	require.Equal(t, service.AuditAuthMethodUserAPIKey, method)
	require.True(t, cOwnAllowed.GetBool(service.ApiKeyVerificationGuardPassedKey))

	cForeignAllowed := newCtx(http.MethodPut, "/api/v1/keys/2", true)
	_, err = h.keyVerificationGuard(cForeignAllowed, 88, 2, nil)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	require.False(t, cForeignAllowed.GetBool(service.ApiKeyVerificationGuardPassedKey))

	cTeamAllowed := newCtx(http.MethodPut, "/api/v1/keys/3", true)
	_, err = h.keyVerificationGuard(cTeamAllowed, 88, 3, nil)
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
	require.False(t, cTeamAllowed.GetBool(service.ApiKeyVerificationGuardPassedKey))
}

type featureToggleSettingRepoStub struct {
	values map[string]string
}

func (r *featureToggleSettingRepoStub) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}
func (r *featureToggleSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	v, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}
func (r *featureToggleSettingRepoStub) Set(context.Context, string, string) error { return nil }
func (r *featureToggleSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *featureToggleSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	return nil
}
func (r *featureToggleSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	return r.values, nil
}
func (r *featureToggleSettingRepoStub) Delete(context.Context, string) error { return nil }

func TestPersonalAPIKeyHandler_DisabledByFeatureToggleReturns403BeforeVerify(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &stubPersonalKeyRepoHandler{byUser: map[int64]*service.UserPersonalAPIKey{}}
	settingSvc := service.NewSettingService(&featureToggleSettingRepoStub{
		values: map[string]string{service.SettingKeyPersonalAPIKeyEnabled: "false"},
	}, nil)
	personalSvc := service.NewUserPersonalAPIKeyService(repo, settingSvc)

	user := &service.User{ID: 88, Email: "ops@example.com", Status: service.StatusActive, SignupSource: "email"}
	require.NoError(t, user.SetPassword("my-secret-pass"))
	verifySvc := service.NewAPIKeyVerificationService(
		&handlerVerifyUserRepo{user: user},
		nil, nil, nil, nil,
		newHandlerVerifyStore(),
	)

	h := NewAPIKeyHandler(nil, nil)
	h.SetPersonalAPIKeyService(personalSvc)
	h.SetVerificationService(verifySvc)
	r := newPersonalAPIKeyTestRouter(h, 88)

	for _, tc := range []struct {
		method string
		body   string
	}{
		{http.MethodGet, ""},
		{http.MethodPost, `{}`},
		{http.MethodPut, `{"allow_api_key_write":true}`},
		{http.MethodDelete, ""},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/v1/user/personal-api-key", bytes.NewBufferString(tc.body)))
		require.Equal(t, http.StatusForbidden, w.Code, "%s should fail with 403", tc.method)
		require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_DISABLED", "%s response=%s", tc.method, w.Body.String())
	}
}
