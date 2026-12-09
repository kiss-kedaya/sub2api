package handler

import (
	"context"
	"database/sql"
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

type webhookContractEncryptor struct{}

func (webhookContractEncryptor) EncryptString(v string) (string, error) { return "cipher:" + v, nil }
func (webhookContractEncryptor) DecryptString(v string) (string, error) {
	return strings.TrimPrefix(v, "cipher:"), nil
}

func TestUserWebhookNotifyHandler_FeatureTogglesAndCRUD(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("list returns both channels by default and omits credentials", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`SELECT channel_type, webhook_url_encrypted, secret_encrypted, enabled`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"channel_type", "u", "s", "e"}).
				AddRow("feishu", "cipher:https://open.feishu.cn/open-apis/bot/v2/hook/secret-hook", "cipher:sec-val", true))

		h := NewUserWebhookNotifyHandler(notify.NewUserWebhookService(db, webhookContractEncryptor{}), nil)
		h.SetSettingService(service.NewSettingService(&barkToggleSettingRepoStub{values: map[string]string{}}, nil))

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Next()
		})
		r.GET("/user/notify-channels", h.ListChannels)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://example.test/user/notify-channels", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.Contains(t, w.Body.String(), `"channel_type":"feishu"`)
		require.Contains(t, w.Body.String(), `"configured":true`)
		require.Contains(t, w.Body.String(), `"secret_configured":true`)
		require.Contains(t, w.Body.String(), `"channel_type":"wecom"`)
		require.NotContains(t, w.Body.String(), "secret-hook")
		require.NotContains(t, w.Body.String(), "sec-val")
		require.NotContains(t, w.Body.String(), "cipher:")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("disabled feature toggle blocks channel endpoints without hitting DB", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		h := NewUserWebhookNotifyHandler(notify.NewUserWebhookService(db, webhookContractEncryptor{}), nil)
		h.SetSettingService(service.NewSettingService(&barkToggleSettingRepoStub{
			values: map[string]string{
				service.SettingKeyFeishuNotifyEnabled: "false",
				service.SettingKeyWeComNotifyEnabled:  "false",
			},
		}, nil))

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Next()
		})
		r.GET("/user/notify-channels", h.ListChannels)
		r.PUT("/user/notify-channels/:channel", h.UpdateChannel)
		r.DELETE("/user/notify-channels/:channel", h.DeleteChannel)
		r.POST("/user/notify-channels/:channel/test", h.TestChannel)

		wList := httptest.NewRecorder()
		r.ServeHTTP(wList, httptest.NewRequest(http.MethodGet, "https://example.test/user/notify-channels", nil))
		require.Equal(t, http.StatusForbidden, wList.Code)
		require.Contains(t, wList.Body.String(), "NOTIFY_CHANNELS_DISABLED")

		wPut := httptest.NewRecorder()
		r.ServeHTTP(wPut, httptest.NewRequest(http.MethodPut, "https://example.test/user/notify-channels/feishu", strings.NewReader(`{"enabled":true}`)))
		require.Equal(t, http.StatusForbidden, wPut.Code)
		require.Contains(t, wPut.Body.String(), "FEISHU_NOTIFY_DISABLED")

		wTest := httptest.NewRecorder()
		r.ServeHTTP(wTest, httptest.NewRequest(http.MethodPost, "https://example.test/user/notify-channels/wecom/test", nil))
		require.Equal(t, http.StatusForbidden, wTest.Code)
		require.Contains(t, wTest.Body.String(), "WECOM_NOTIFY_DISABLED")

		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects unknown channel, unknown fields, HTTP without opt-in, and invalid URLs", func(t *testing.T) {
		t.Setenv("CRYPTO_ADMIN_ALLOW_HTTP", "false")
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		h := NewUserWebhookNotifyHandler(notify.NewUserWebhookService(db, webhookContractEncryptor{}), nil)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Next()
		})
		r.PUT("/user/notify-channels/:channel", h.UpdateChannel)
		r.POST("/user/notify-channels/:channel/test", h.TestChannel)

		wBadCh := httptest.NewRecorder()
		r.ServeHTTP(wBadCh, httptest.NewRequest(http.MethodPut, "https://example.test/user/notify-channels/slack", strings.NewReader(`{"enabled":true}`)))
		require.Equal(t, http.StatusBadRequest, wBadCh.Code)
		require.Contains(t, wBadCh.Body.String(), "INVALID_NOTIFY_CHANNEL")

		wUnknownField := httptest.NewRecorder()
		r.ServeHTTP(wUnknownField, httptest.NewRequest(http.MethodPut, "https://example.test/user/notify-channels/feishu", strings.NewReader(`{"enabled":true,"user_id":1}`)))
		require.Equal(t, http.StatusBadRequest, wUnknownField.Code)

		wHTTP := httptest.NewRecorder()
		r.ServeHTTP(wHTTP, httptest.NewRequest(http.MethodPut, "http://gateway.example.test/user/notify-channels/feishu", strings.NewReader(`{"enabled":false}`)))
		require.Equal(t, http.StatusForbidden, wHTTP.Code)
		require.Contains(t, wHTTP.Body.String(), "NOTIFY_CHANNEL_HTTPS_REQUIRED")

		wBadURL := httptest.NewRecorder()
		r.ServeHTTP(wBadURL, httptest.NewRequest(http.MethodPut, "https://example.test/user/notify-channels/feishu", strings.NewReader(`{"webhook_url":"https://169.254.169.254/latest","enabled":true}`)))
		require.Equal(t, http.StatusBadRequest, wBadURL.Code)
		require.Contains(t, wBadURL.Body.String(), "WEBHOOK_INVALID_URL")
		require.NotContains(t, wBadURL.Body.String(), "169.254.169.254")

		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("test-send returns 400 WEBHOOK_NOT_CONFIGURED when channel has no saved URL", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted`).
			WithArgs(int64(7), "wecom").
			WillReturnError(sql.ErrNoRows)

		h := NewUserWebhookNotifyHandler(notify.NewUserWebhookService(db, webhookContractEncryptor{}), nil)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Next()
		})
		r.POST("/user/notify-channels/:channel/test", h.TestChannel)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "https://example.test/user/notify-channels/wecom/test", nil))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "WEBHOOK_NOT_CONFIGURED")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("delete removes channel cleanly", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectExec(`DELETE FROM user_notification_channels`).
			WithArgs(int64(7), "feishu").
			WillReturnResult(sqlmock.NewResult(0, 1))

		h := NewUserWebhookNotifyHandler(notify.NewUserWebhookService(db, webhookContractEncryptor{}), nil)
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
			c.Next()
		})
		r.DELETE("/user/notify-channels/:channel", h.DeleteChannel)

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "https://example.test/user/notify-channels/feishu", nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"configured":false`)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestUserWebhookNotifyHandler_SetSettingServiceWiresGlobalCheckers(t *testing.T) {
	db, _, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	svc := notify.NewUserWebhookService(db, webhookContractEncryptor{})
	h := NewUserWebhookNotifyHandler(svc, nil)
	h.SetSettingService(service.NewSettingService(&barkToggleSettingRepoStub{
		values: map[string]string{
			service.SettingKeyFeishuNotifyEnabled: "false",
			service.SettingKeyWeComNotifyEnabled:  "true",
		},
	}, nil))

	feishuEnabled, err := svc.IsChannelGloballyEnabled(context.Background(), "feishu")
	require.NoError(t, err)
	require.False(t, feishuEnabled)

	wecomEnabled, err := svc.IsChannelGloballyEnabled(context.Background(), "wecom")
	require.NoError(t, err)
	require.True(t, wecomEnabled)
}
