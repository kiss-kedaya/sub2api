package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/notify"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type barkContractEncryptor struct{}

type barkFreshVerifierFunc func(context.Context, int64, string) error

func (f barkFreshVerifierFunc) VerifyFreshCode(ctx context.Context, id int64, code string) error {
	return f(ctx, id, code)
}

func (barkContractEncryptor) EncryptString(v string) (string, error) { return "cipher:" + v, nil }
func (barkContractEncryptor) DecryptString(string) (string, error) {
	panic("settings must never decrypt or return the key")
}

func TestBarkSettingsPreserveOmittedKeyAndOnlyClearExplicitly(t *testing.T) {
	for _, test := range []string{"toggle existing off", "toggle existing on", "clear key", "replace key", "missing toggle", "unknown field", "trailing payload", "invalid key", "enable without key"} {
		t.Run(test, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			h := NewUserBarkHandler(notify.NewUserBarkService(db, barkContractEncryptor{}), nil, nil)
			h.verifier = barkFreshVerifierFunc(func(context.Context, int64, string) error { return nil })
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
				c.Next()
			})
			r.PUT("/user/bark", h.UpdateBarkSettings)
			body, want := `{"enabled":false}`, http.StatusOK
			switch test {
			case "toggle existing off":
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT bark_device_key_encrypted,bark_notify_enabled FROM users`).WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows([]string{"key", "enabled"}).AddRow("", true))
				mock.ExpectExec(`UPDATE users SET bark_device_key_encrypted`).WithArgs("", false, int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			case "toggle existing on":
				body = `{"enabled":true}`
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT bark_device_key_encrypted,bark_notify_enabled FROM users`).WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows([]string{"key", "enabled"}).AddRow("existing-cipher", true))
				mock.ExpectRollback()
			case "clear key":
				body = `{"device_key":"","enabled":false}`
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT bark_device_key_encrypted,bark_notify_enabled FROM users`).WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows([]string{"key", "enabled"}).AddRow("", false))
				mock.ExpectExec(`UPDATE users SET bark_device_key_encrypted`).WithArgs("", false, int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			case "replace key":
				body = `{"device_key":"fixture-new-key","enabled":true}`
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT bark_device_key_encrypted,bark_notify_enabled FROM users`).WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows([]string{"key", "enabled"}).AddRow("", false))
				mock.ExpectExec(`UPDATE users SET bark_device_key_encrypted`).WithArgs("cipher:fixture-new-key", true, int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			case "missing toggle":
				body = `{"device_key":"fixture-new-key"}`
				want = 400
			case "unknown field":
				body = `{"enabled":true,"user_id":2}`
				want = 400
			case "trailing payload":
				body = `{"enabled":true}{}`
				want = 400
			case "invalid key":
				body = `{"enabled":true,"device_key":"https://example.test/private-key"}`
				want = 400
			case "enable without key":
				body = `{"enabled":true}`
				mock.ExpectBegin()
				mock.ExpectQuery(`SELECT bark_device_key_encrypted,bark_notify_enabled FROM users`).WithArgs(int64(1)).WillReturnRows(sqlmock.NewRows([]string{"key", "enabled"}).AddRow("", false))
				mock.ExpectRollback()
				want = 400
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("PUT", "https://example.test/user/bark", strings.NewReader(body)))
			require.Equal(t, want, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			require.NotContains(t, w.Body.String(), "fixture-new-key")
			require.NotContains(t, w.Body.String(), "cipher:")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestBarkUpdateDoesNotConsultTotpVerifier(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	h := NewUserBarkHandler(notify.NewUserBarkService(db, barkContractEncryptor{}), nil, nil)
	called := false
	h.verifier = barkFreshVerifierFunc(func(_ context.Context, _ int64, _ string) error {
		called = true
		return service.ErrTotpInvalidCode
	})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	r.PUT("/user/bark", h.UpdateBarkSettings)
	req := httptest.NewRequest(http.MethodPut, "https://example.test/user/bark",
		strings.NewReader(`{"device_key":"fixture-new-key","enabled":true}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	// The save path must not demand a fresh TOTP code any more.
	require.False(t, called, "update must not consult the TOTP verifier")
	require.NotContains(t, w.Body.String(), "TOTP")
	_ = mock.ExpectationsWereMet()
}

func TestBarkHTTPOptInStillEnforcesHTTPS(t *testing.T) {
	for _, allowHTTP := range []string{"false", "true"} {
		t.Run(allowHTTP, func(t *testing.T) {
			t.Setenv("CRYPTO_ADMIN_ALLOW_HTTP", allowHTTP)
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			h := NewUserBarkHandler(notify.NewUserBarkService(db, barkContractEncryptor{}), nil, nil)
			called := false
			h.verifier = barkFreshVerifierFunc(func(_ context.Context, _ int64, _ string) error {
				called = true
				return service.ErrTotpInvalidCode
			})
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
				c.Next()
			})
			router.PUT("/user/bark", h.UpdateBarkSettings)
			req := httptest.NewRequest(http.MethodPut, "http://gateway.example.test/user/bark",
				strings.NewReader(`{"enabled":false}`))
			result := httptest.NewRecorder()
			router.ServeHTTP(result, req)
			require.False(t, called)
			if allowHTTP == "false" {
				require.Equal(t, http.StatusForbidden, result.Code, result.Body.String())
				require.Contains(t, result.Body.String(), "BARK_HTTPS_REQUIRED")
			} else {
				require.NotContains(t, result.Body.String(), "BARK_HTTPS_REQUIRED")
			}
			require.Equal(t, "no-store", result.Header().Get("Cache-Control"))
			_ = mock.ExpectationsWereMet()
		})
	}
}

type barkToggleSettingRepoStub struct {
	values map[string]string
}

func (r *barkToggleSettingRepoStub) Get(context.Context, string) (*service.Setting, error) {
	return nil, service.ErrSettingNotFound
}
func (r *barkToggleSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	v, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}
func (r *barkToggleSettingRepoStub) Set(context.Context, string, string) error { return nil }
func (r *barkToggleSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *barkToggleSettingRepoStub) SetMultiple(context.Context, map[string]string) error {
	return nil
}
func (r *barkToggleSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	return r.values, nil
}
func (r *barkToggleSettingRepoStub) Delete(context.Context, string) error { return nil }

func TestBarkHandler_DisabledByFeatureToggleBlocksUsersAllowsAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Regular user is rejected with 403 BARK_NOTIFY_DISABLED without hitting DB.
	{
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		h := NewUserBarkHandler(notify.NewUserBarkService(db, barkContractEncryptor{}), nil, nil)
		h.SetSettingService(service.NewSettingService(&barkToggleSettingRepoStub{
			values: map[string]string{service.SettingKeyBarkNotifyEnabled: "false"},
		}, nil))

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleUser)
			c.Next()
		})
		r.GET("/user/bark", h.GetBarkSettings)
		r.PUT("/user/bark", h.UpdateBarkSettings)

		wGet := httptest.NewRecorder()
		r.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "https://example.test/user/bark", nil))
		require.Equal(t, http.StatusForbidden, wGet.Code)
		require.Contains(t, wGet.Body.String(), "BARK_NOTIFY_DISABLED")

		wPut := httptest.NewRecorder()
		r.ServeHTTP(wPut, httptest.NewRequest(http.MethodPut, "https://example.test/user/bark", strings.NewReader(`{"enabled":true}`)))
		require.Equal(t, http.StatusForbidden, wPut.Code)
		require.Contains(t, wPut.Body.String(), "BARK_NOTIFY_DISABLED")
		require.NoError(t, mock.ExpectationsWereMet())
	}

	// 2. Primary/admin user remains allowed so /admin/crypto wallet alerts continue to function.
	{
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`SELECT bark_device_key_encrypted, bark_notify_enabled FROM users WHERE id = \$1`).
			WithArgs(int64(1)).
			WillReturnRows(sqlmock.NewRows([]string{"bark_device_key_encrypted", "bark_notify_enabled"}).AddRow("cipher:admin-key", true))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT bark_device_key_encrypted,bark_notify_enabled FROM users`).
			WithArgs(int64(1)).
			WillReturnRows(sqlmock.NewRows([]string{"key", "enabled"}).AddRow("", false))
		mock.ExpectExec(`UPDATE users SET bark_device_key_encrypted`).
			WithArgs("cipher:admin-new-key", true, int64(1)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		h := NewUserBarkHandler(notify.NewUserBarkService(db, barkContractEncryptor{}), nil, nil)
		h.SetSettingService(service.NewSettingService(&barkToggleSettingRepoStub{
			values: map[string]string{service.SettingKeyBarkNotifyEnabled: "false"},
		}, nil))

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
			c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
			c.Next()
		})
		r.GET("/user/bark", h.GetBarkSettings)
		r.PUT("/user/bark", h.UpdateBarkSettings)

		wGet := httptest.NewRecorder()
		r.ServeHTTP(wGet, httptest.NewRequest(http.MethodGet, "https://example.test/user/bark", nil))
		require.Equal(t, http.StatusOK, wGet.Code, wGet.Body.String())
		require.Contains(t, wGet.Body.String(), `"configured":true`)

		wPut := httptest.NewRecorder()
		r.ServeHTTP(wPut, httptest.NewRequest(http.MethodPut, "https://example.test/user/bark", strings.NewReader(`{"device_key":"admin-new-key","enabled":true}`)))
		require.Equal(t, http.StatusOK, wPut.Code, wPut.Body.String())
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
