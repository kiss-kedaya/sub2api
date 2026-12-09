package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/notify/webhook"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type prefixEncryptor struct{}

func (prefixEncryptor) EncryptString(s string) (string, error) { return "enc:" + s, nil }
func (prefixEncryptor) DecryptString(s string) (string, error) {
	return strings.TrimPrefix(s, "enc:"), nil
}

type webhookRoundTripFunc func(*http.Request) (*http.Response, error)

func (f webhookRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testPublicResolverCtx() context.Context {
	return urlvalidator.WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
}

func TestUserWebhookService_UpdateSettingsLifecycleAndSecretSafety(t *testing.T) {
	feishuURL1 := "https://open.feishu.cn/open-apis/bot/v2/hook/11111111-2222-3333-4444-555555555555"
	feishuURL2 := "https://open.larksuite.com/open-apis/bot/v2/hook/aaaa-bbbb-cccc-dddd"
	secret1 := "synthetic-feishu-secret-1"

	t.Run("create feishu channel with signing secret", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM users WHERE id = \$1`).WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))
		mock.ExpectQuery(`SELECT webhook_url_encrypted, secret_encrypted, enabled`).WithArgs(int64(9), "feishu").WillReturnError(sql.ErrNoRows)
		mock.ExpectExec(`INSERT INTO user_notification_channels`).
			WithArgs(int64(9), "feishu", "enc:"+feishuURL1, "enc:"+secret1, true).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		svc := NewUserWebhookService(db, prefixEncryptor{})
		st, err := svc.UpdateSettings(context.Background(), 9, webhook.ProviderFeishu, &feishuURL1, &secret1, false, true)
		require.NoError(t, err)
		require.Equal(t, UserWebhookChannelStatus{
			ChannelType:      "feishu",
			Configured:       true,
			SecretConfigured: true,
			Enabled:          true,
		}, st)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("changing feishu URL without new secret clears old signing secret", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM users WHERE id = \$1`).WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))
		mock.ExpectQuery(`SELECT webhook_url_encrypted, secret_encrypted, enabled`).
			WithArgs(int64(9), "feishu").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+feishuURL1, "enc:"+secret1, true))
		mock.ExpectExec(`INSERT INTO user_notification_channels`).
			WithArgs(int64(9), "feishu", "enc:"+feishuURL2, "", true).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		svc := NewUserWebhookService(db, prefixEncryptor{})
		st, err := svc.UpdateSettings(context.Background(), 9, webhook.ProviderFeishu, &feishuURL2, nil, false, true)
		require.NoError(t, err)
		require.True(t, st.Configured)
		require.False(t, st.SecretConfigured)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("omitting URL retains URL and allows clear_secret", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM users WHERE id = \$1`).WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))
		mock.ExpectQuery(`SELECT webhook_url_encrypted, secret_encrypted, enabled`).
			WithArgs(int64(9), "feishu").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+feishuURL1, "enc:"+secret1, true))
		mock.ExpectExec(`INSERT INTO user_notification_channels`).
			WithArgs(int64(9), "feishu", "enc:"+feishuURL1, "", false).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		svc := NewUserWebhookService(db, prefixEncryptor{})
		st, err := svc.UpdateSettings(context.Background(), 9, webhook.ProviderFeishu, nil, nil, true, false)
		require.NoError(t, err)
		require.True(t, st.Configured)
		require.False(t, st.SecretConfigured)
		require.False(t, st.Enabled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("empty webhook_url deletes row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM users WHERE id = \$1`).WithArgs(int64(9)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))
		mock.ExpectQuery(`SELECT webhook_url_encrypted, secret_encrypted, enabled`).
			WithArgs(int64(9), "wecom").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k", "", true))
		mock.ExpectExec(`DELETE FROM user_notification_channels`).
			WithArgs(int64(9), "wecom").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		empty := ""
		svc := NewUserWebhookService(db, prefixEncryptor{})
		st, err := svc.UpdateSettings(context.Background(), 9, webhook.ProviderWeCom, &empty, nil, false, false)
		require.NoError(t, err)
		require.False(t, st.Configured)
		require.False(t, st.Enabled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects secret on wecom and private URLs without touching DB", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		svc := NewUserWebhookService(db, prefixEncryptor{})
		wecomURL := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=ok-key"
		_, err = svc.UpdateSettings(context.Background(), 9, webhook.ProviderWeCom, &wecomURL, &secret1, false, true)
		require.ErrorIs(t, err, ErrWebhookInvalidSecret)

		badURL := "https://127.0.0.1/open-apis/bot/v2/hook/abc"
		_, err = svc.UpdateSettings(context.Background(), 9, webhook.ProviderFeishu, &badURL, nil, false, true)
		require.ErrorIs(t, err, ErrWebhookInvalidURL)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestWebhookNotificationChannel_HubDeliveryAndAdminIsolation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.MatchExpectationsInOrder(false)

	feishuURL := "https://open.feishu.cn/open-apis/bot/v2/hook/synthetic-hook-id"
	wecomURL := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-wecom-id"

	var receivedMu sync.Mutex
	var receivedHosts []string
	svc := NewUserWebhookService(db, prefixEncryptor{})
	svc.sender = webhook.NewSender(&http.Client{
		Transport: webhookRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			receivedMu.Lock()
			receivedHosts = append(receivedHosts, req.URL.Host)
			receivedMu.Unlock()
			var payload map[string]any
			require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"errcode":0}`)),
				Header:     http.Header{},
			}, nil
		}),
	})

	hub := service.NewNotificationHub()
	hub.SetCooldown(0)
	hub.Register(
		NewWebhookNotificationChannel(svc, webhook.ProviderFeishu),
		NewWebhookNotificationChannel(svc, webhook.ProviderWeCom),
	)

	// 1. Admin operational messages must NEVER reach personal user webhook channels (no DB queries).
	adminRes := hub.Publish(testPublicResolverCtx(), service.NotificationMessage{
		EventKind: "ops.push",
		Target:    service.NotificationTargetAdmins,
		Title:     "private upstream alert",
		Body:      "do not send to personal bots",
	})
	require.Empty(t, adminRes.Delivered)
	require.Empty(t, adminRes.Failed)
	require.Empty(t, receivedHosts)

	// 1b. Subsite operational upstream-account alerts must also NEVER reach personal webhooks.
	opsRes := hub.Publish(testPublicResolverCtx(), service.NotificationMessage{
		EventKind: "ops.push",
		Target:    service.NotificationUserTarget(42),
		Group:     "upstream-balance",
		Title:     "上游账户余额不足",
		Body:      "Account #7 balance low",
	})
	require.Empty(t, opsRes.Delivered)
	require.Empty(t, opsRes.Failed)
	require.Empty(t, receivedHosts)

	// 2. User-targeted message fans out to enabled channels and skips globally disabled ones.
	svc.SetChannelEnabledChecker(webhook.ProviderWeCom, func(context.Context) (bool, error) { return false, nil })
	mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted, c\.enabled`).
		WithArgs(int64(42), "feishu").
		WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+feishuURL, "enc:sec1", true))

	userRes := hub.Publish(testPublicResolverCtx(), service.NotificationMessage{
		EventKind: "ops.push",
		Target:    service.NotificationUserTarget(42),
		Title:     "余额不足",
		Body:      "当前余额 1.00",
		Level:     service.NotificationLevelWarning,
	})
	require.Equal(t, []string{"feishu"}, userRes.Delivered)
	require.Empty(t, userRes.Failed)
	require.Equal(t, []string{"open.feishu.cn"}, receivedHosts)

	// 3. Re-enable WeCom and confirm both channels deliver.
	svc.SetChannelEnabledChecker(webhook.ProviderWeCom, func(context.Context) (bool, error) { return true, nil })
	mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted, c\.enabled`).
		WithArgs(int64(42), "feishu").
		WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+feishuURL, "", true))
	mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted, c\.enabled`).
		WithArgs(int64(42), "wecom").
		WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+wecomURL, "", true))

	bothRes := hub.Publish(testPublicResolverCtx(), service.NotificationMessage{
		EventKind: "ops.push",
		Target:    service.NotificationUserTarget(42),
		Title:     "充值到账",
		Body:      "余额 +50.000",
		Level:     service.NotificationLevelInfo,
	})
	require.Equal(t, []string{"feishu", "wecom"}, bothRes.Delivered)
	require.Empty(t, bothRes.Failed)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUserWebhookService_TestSendDoesNotLeakUpstreamErrors(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	wecomURL := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-secret-token"
	mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted`).
		WithArgs(int64(7), "wecom").
		WillReturnRows(sqlmock.NewRows([]string{"u", "s"}).AddRow("enc:"+wecomURL, ""))

	svc := NewUserWebhookService(db, prefixEncryptor{})
	svc.sender = webhook.NewSender(&http.Client{
		Transport: webhookRoundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":93000,"errmsg":"invalid webhook url secret-detail"}`)),
				Header:     http.Header{},
			}, nil
		}),
	})

	err = svc.TestSend(testPublicResolverCtx(), 7, webhook.ProviderWeCom)
	require.ErrorIs(t, err, ErrWebhookTestFailed)
	require.NotContains(t, err.Error(), "synthetic-secret-token")
	require.NotContains(t, err.Error(), "93000")
	require.NotContains(t, err.Error(), "secret-detail")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUserWebhookService_DynamicBrandingAndSubsiteIsolation(t *testing.T) {
	feishuURL := "https://open.feishu.cn/open-apis/bot/v2/hook/synthetic-brand-hook"
	wecomURL := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-brand-key"

	t.Run("main-site user receives dynamic site_name in TestSend and SendToUser", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		var payloads []string
		svc := NewUserWebhookService(db, prefixEncryptor{})
		svc.SetBrandResolver(func(context.Context, int64) string { return "Acme Gateway" })
		svc.sender = webhook.NewSender(&http.Client{
			Transport: webhookRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				raw, readErr := io.ReadAll(req.Body)
				require.NoError(t, readErr)
				payloads = append(payloads, string(raw))
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"errcode":0}`)),
					Header:     http.Header{},
				}, nil
			}),
		})

		mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted`).
			WithArgs(int64(7), "feishu").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s"}).AddRow("enc:"+feishuURL, ""))
		require.NoError(t, svc.TestSend(testPublicResolverCtx(), 7, webhook.ProviderFeishu))

		mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted, c\.enabled`).
			WithArgs(int64(7), "wecom").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+wecomURL, "", true))
		require.NoError(t, svc.SendToUser(testPublicResolverCtx(), 7, webhook.ProviderWeCom, webhook.Message{
			Title: "余额不足",
			Body:  "当前余额 1.00",
		}))

		require.Len(t, payloads, 2)
		require.Contains(t, payloads[0], "[Acme Gateway]")
		require.Contains(t, payloads[0], "Acme Gateway 个人消息通知")
		require.Contains(t, payloads[1], "[Acme Gateway] 余额不足")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("active subsite context overrides main-site resolver and never leaks main-site brand", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		var payloads []string
		svc := NewUserWebhookService(db, prefixEncryptor{})
		svc.SetBrandResolver(func(context.Context, int64) string { return "MainSite Brand" })
		svc.sender = webhook.NewSender(&http.Client{
			Transport: webhookRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				raw, readErr := io.ReadAll(req.Body)
				require.NoError(t, readErr)
				payloads = append(payloads, string(raw))
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"code":0,"errcode":0}`)),
					Header:     http.Header{},
				}, nil
			}),
		})

		subsiteCtx := service.WithSubsiteTenant(testPublicResolverCtx(), &service.SubsiteTenant{
			ID:       55,
			Status:   service.SubsiteStatusActive,
			SiteName: "Aurora Relay",
			Domain:   "aurora.example.test",
		})

		mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted`).
			WithArgs(int64(88), "feishu").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s"}).AddRow("enc:"+feishuURL, ""))
		require.NoError(t, svc.TestSend(subsiteCtx, 88, webhook.ProviderFeishu))

		mock.ExpectQuery(`SELECT c\.webhook_url_encrypted, c\.secret_encrypted, c\.enabled`).
			WithArgs(int64(88), "wecom").
			WillReturnRows(sqlmock.NewRows([]string{"u", "s", "e"}).AddRow("enc:"+wecomURL, "", true))
		require.NoError(t, svc.SendToUser(subsiteCtx, 88, webhook.ProviderWeCom, webhook.Message{
			Title: "充值到账",
			Body:  "余额 +10.000",
		}))

		require.Len(t, payloads, 2)
		for _, p := range payloads {
			require.Contains(t, p, "Aurora Relay")
			require.NotContains(t, p, "MainSite Brand")
		}
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestPushAdapter_OperationalBarkOnlyNeverQueriesPersonalWebhooks(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	barkSvc := NewUserBarkService(db, prefixEncryptor{})
	webhookSvc := NewUserWebhookService(db, prefixEncryptor{})
	adapter := &PushAdapter{svc: barkSvc, webhooks: webhookSvc}

	// BarkReadyForUser must only check Bark (users table) and return false when Bark is not configured,
	// even when webhooks is attached (never querying user_notification_channels).
	mock.ExpectQuery(`SELECT bark_device_key_encrypted, bark_notify_enabled FROM users WHERE id = \$1`).
		WithArgs(int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"k", "e"}).AddRow("", false))
	require.False(t, adapter.BarkReadyForUser(context.Background(), 77))

	// PushBarkToUser queries only Bark and never touches user_notification_channels.
	mock.ExpectQuery(`SELECT bark_device_key_encrypted, bark_notify_enabled FROM users WHERE id = \$1`).
		WithArgs(int64(77)).
		WillReturnRows(sqlmock.NewRows([]string{"k", "e"}).AddRow("", false))
	require.NoError(t, adapter.PushBarkToUser(context.Background(), 77, "上游账户余额不足", "account #5", "upstream-balance"))
	require.NoError(t, mock.ExpectationsWereMet())
}
