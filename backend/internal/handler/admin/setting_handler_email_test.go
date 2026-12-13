//go:build unit

package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newSMTPTestHandler(t *testing.T, stored map[string]string) (*SettingHandler, *settingHandlerRepoStub) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &settingHandlerRepoStub{values: stored}
	svc := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	emailSvc := service.NewEmailService(repo, nil)
	return NewSettingHandler(svc, emailSvc, nil, nil, nil, nil, nil), repo
}

func bindSMTPRequest[T any](t *testing.T, body string) T {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req

	var payload T
	require.NoError(t, c.ShouldBindJSON(&payload))
	return payload
}

func TestTestSMTPRequestUseTLSOmissionFallsBackToSavedSetting(t *testing.T) {
	req := bindSMTPRequest[TestSMTPRequest](t, `{}`)

	require.Nil(t, req.SMTPUseTLS)
	require.True(t, resolveSMTPUseTLS(req.SMTPUseTLS, &email.SMTPConfig{UseTLS: true}))
}

func TestTestSMTPRequestExplicitFalseOverridesSavedUseTLS(t *testing.T) {
	req := bindSMTPRequest[TestSMTPRequest](t, `{"smtp_use_tls":false}`)

	require.NotNil(t, req.SMTPUseTLS)
	require.False(t, resolveSMTPUseTLS(req.SMTPUseTLS, &email.SMTPConfig{UseTLS: true}))
}

func TestTestSMTPRequestExplicitTrueOverridesMissingSavedUseTLS(t *testing.T) {
	req := bindSMTPRequest[TestSMTPRequest](t, `{"smtp_use_tls":true}`)

	require.NotNil(t, req.SMTPUseTLS)
	require.True(t, resolveSMTPUseTLS(req.SMTPUseTLS, nil))
}

func TestSendTestEmailRequestPreservesUseTLSOmissionSemantics(t *testing.T) {
	omitted := bindSMTPRequest[SendTestEmailRequest](t, `{"email":"admin@example.com"}`)
	explicitFalse := bindSMTPRequest[SendTestEmailRequest](t, `{"email":"admin@example.com","smtp_use_tls":false}`)
	saved := &email.SMTPConfig{UseTLS: true}

	require.True(t, resolveSMTPUseTLS(omitted.SMTPUseTLS, saved))
	require.False(t, resolveSMTPUseTLS(explicitFalse.SMTPUseTLS, saved))
}

// 对外错误必须是固定分类：不能把 host/port、也不能把「策略拒绝 / 解析失败 /
// 拒绝连接」的差异带出去，否则等于给了一个内网 host:port 状态预言机。
func TestSMTPTestFailureMessageDoesNotLeakTargetDetails(t *testing.T) {
	for _, err := range []error{
		email.ErrSMTPTargetBlocked,
		email.ErrEmailNotConfigured,
	} {
		message := smtpTestPublicMessage(err)
		require.Equal(t, "SMTP connection test failed: unable to connect or authenticate", message)
		require.NotContains(t, message, "127.0.0.1")
		require.NotContains(t, message, "target not allowed")
	}
}

func TestSMTPTestAndSendEmail_CredentialOriginBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	relaysJSON, err := json.Marshal([]email.SMTPRelayConfig{
		{
			ID:       "backup-1",
			Name:     "Backup",
			Enabled:  true,
			Priority: 10,
			Weight:   1,
			Host:     "relay1.example.test",
			Port:     587,
			Username: "relay-user",
			Password: "saved-relay-password",
			UseTLS:   true,
		},
	})
	require.NoError(t, err)

	h, _ := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySMTPHost:     "primary.example.test",
		service.SettingKeySMTPPort:     "587",
		service.SettingKeySMTPUsername: "primary-user",
		service.SettingKeySMTPPassword: "saved-primary-password",
		service.SettingKeySMTPFrom:     "noreply@example.com",
		service.SettingKeySMTPRelays:   string(relaysJSON),
	})

	doPost := func(handler gin.HandlerFunc, payload map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = req
		handler(c)
		return rec
	}

	// Primary host changed without new password -> rejected (never reuses saved primary password).
	rec := doPost(h.TestSMTPConnection, map[string]any{
		"smtp_host": "other.example.test",
		"smtp_port": 587,
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "SMTP password is required when changing SMTP host or port")

	// Primary port changed without new password -> rejected.
	rec = doPost(h.TestSMTPConnection, map[string]any{
		"smtp_host": "primary.example.test",
		"smtp_port": 465,
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "SMTP password is required when changing SMTP host or port")

	// Backup relay host changed without new password -> rejected.
	rec = doPost(h.TestSMTPConnection, map[string]any{
		"relay_id":  "backup-1",
		"smtp_host": "evil.example.test",
		"smtp_port": 587,
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "SMTP password is required when changing SMTP host or port")

	// SendTestEmail host changed without new password -> rejected.
	rec = doPost(h.SendTestEmail, map[string]any{
		"email":     "admin@example.com",
		"smtp_host": "other.example.test",
		"smtp_port": 587,
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "SMTP password is required when changing SMTP host or port")

	// SendTestEmail failure returns sanitized public message, never raw err.Error() or dial details.
	rec = doPost(h.SendTestEmail, map[string]any{
		"email":         "admin@example.com",
		"smtp_host":     "127.0.0.1",
		"smtp_port":     587,
		"smtp_password": "explicit-password",
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "SMTP connection test failed: unable to connect or authenticate")
	require.NotContains(t, rec.Body.String(), "127.0.0.1")
	require.NotContains(t, rec.Body.String(), "Failed to send test email:")
}

func TestUpdateSettings_SMTPRelaysAndOriginBinding(t *testing.T) {
	h, repo := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySMTPHost:     "primary.example.test",
		service.SettingKeySMTPPort:     "587",
		service.SettingKeySMTPUsername: "user@example.com",
		service.SettingKeySMTPPassword: "old-primary-password",
		service.SettingKeySMTPFrom:     "noreply@example.com",
	})

	// 1. Changing primary host without new password clears stored password.
	rec := doUpdateSettings(t, h, map[string]any{
		"smtp_host": "new-primary.example.test",
		"smtp_port": 587,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "new-primary.example.test", repo.values[service.SettingKeySMTPHost])
	require.Equal(t, "", repo.values[service.SettingKeySMTPPassword], "changing primary host without new password must clear stored password")
	require.Contains(t, rec.Body.String(), `"smtp_password_configured":false`)

	// 2. Saving backup relays and dispatch strategy persists secrets but never returns plaintext password.
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_dispatch_strategy": "weighted_round_robin",
		"smtp_relays": []map[string]any{
			{
				"id":             "relay-1",
				"name":           "Backup One",
				"enabled":        true,
				"priority":       10,
				"weight":         5,
				"host":           "relay1.example.test",
				"port":           587,
				"username":       "r1",
				"password":       "relay-secret-pass",
				"from":           "alerts@example.com",
				"use_tls":        true,
				"max_per_minute": 20,
				"max_per_hour":   200,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "weighted_round_robin", repo.values[service.SettingKeySMTPDispatchStrategy])
	require.NotContains(t, rec.Body.String(), "relay-secret-pass", "API response must never leak relay plaintext password")
	require.Contains(t, rec.Body.String(), `"password_configured":true`)
	require.Contains(t, rec.Body.String(), `"smtp_relay_statuses"`)

	// 3. Updating relay weight without changing host/port preserves stored relay password.
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-1",
				"name":     "Backup One",
				"enabled":  true,
				"priority": 10,
				"weight":   9,
				"host":     "relay1.example.test",
				"port":     587,
				"username": "r1",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	savedRelays := email.ParseSMTPRelays(repo.values[service.SettingKeySMTPRelays])
	require.Len(t, savedRelays, 1)
	require.Equal(t, "relay-secret-pass", savedRelays[0].Password)
	require.Equal(t, 9, savedRelays[0].Weight)

	// 4. Changing relay host without new password clears stored relay password (credential-origin binding).
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-1",
				"name":     "Backup One",
				"enabled":  true,
				"priority": 10,
				"weight":   9,
				"host":     "relay2.example.test",
				"port":     587,
				"username": "r1",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	savedRelays = email.ParseSMTPRelays(repo.values[service.SettingKeySMTPRelays])
	require.Len(t, savedRelays, 1)
	require.Equal(t, "", savedRelays[0].Password, "changing relay host without new password must clear stored password")
	require.False(t, savedRelays[0].PasswordConfigured)

	// 5. Partial update omitting smtp_relays and smtp_dispatch_strategy keeps existing values.
	rec = doUpdateSettings(t, h, map[string]any{
		"risk_control_enabled": true,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "weighted_round_robin", repo.values[service.SettingKeySMTPDispatchStrategy])
	require.Len(t, email.ParseSMTPRelays(repo.values[service.SettingKeySMTPRelays]), 1)
}

func TestUpdateSettings_SMTPRelaysAtRestEncryptionAndOriginBinding(t *testing.T) {
	cipher, err := atrest.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	atrest.Configure(cipher)
	t.Cleanup(atrest.Reset)

	// Start with a legacy plaintext relay in settings to verify transparent upgrade on save.
	legacyRelays := `[{"id":"relay-1","name":"Legacy","enabled":true,"priority":10,"weight":2,"host":"relay1.example.test","port":587,"username":"r1","password":"legacy-relay-secret","use_tls":true}]`
	h, repo := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySMTPRelays: legacyRelays,
	})

	// 1. Updating relay weight without supplying password preserves the legacy secret and encrypts it at rest.
	rec := doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-1",
				"name":     "Legacy Upgraded",
				"enabled":  true,
				"priority": 10,
				"weight":   7,
				"host":     "relay1.example.test",
				"port":     587,
				"username": "r1",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	rawStored := repo.values[service.SettingKeySMTPRelays]
	require.NotContains(t, rawStored, "legacy-relay-secret", "stored smtp_relays must not contain plaintext password when at-rest sealing is enabled")
	require.Contains(t, rawStored, atrest.Prefix)
	require.NotContains(t, rec.Body.String(), "legacy-relay-secret")
	require.NotContains(t, rec.Body.String(), atrest.Prefix)
	require.Contains(t, rec.Body.String(), `"password_configured":true`)

	decrypted, err := email.ParseSMTPRelaysStrict(rawStored)
	require.NoError(t, err)
	require.Len(t, decrypted, 1)
	require.Equal(t, "legacy-relay-secret", decrypted[0].Password)
	require.Equal(t, 7, decrypted[0].Weight)

	// 2. Changing relay host without supplying password clears the encrypted password (credential-origin binding).
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-1",
				"name":     "Moved Host",
				"enabled":  true,
				"priority": 10,
				"weight":   7,
				"host":     "relay2.example.test",
				"port":     587,
				"username": "r1",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"password_configured":false`)
	decrypted, err = email.ParseSMTPRelaysStrict(repo.values[service.SettingKeySMTPRelays])
	require.NoError(t, err)
	require.Len(t, decrypted, 1)
	require.Empty(t, decrypted[0].Password)
	require.False(t, decrypted[0].PasswordConfigured)
}

func TestAdminSettings_UndecryptableSMTPRelayDoesNotLockOutAndCanBeRepairedOrPreserved(t *testing.T) {
	// Store one encrypted relay with key, then reset key to simulate undecryptable ciphertext.
	cipher, err := atrest.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	atrest.Configure(cipher)
	storedEnc, err := email.MarshalSMTPRelaysForStorage([]email.SMTPRelayConfig{
		{
			ID:       "relay-broken",
			Name:     "Disabled Broken",
			Enabled:  false,
			Priority: 20,
			Weight:   1,
			Host:     "broken.example.test",
			Port:     587,
			Username: "u1",
			Password: "old-secret-password",
			UseTLS:   true,
		},
	})
	require.NoError(t, err)
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	h, repo := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySMTPHost:     "primary.example.test",
		service.SettingKeySMTPPort:     "587",
		service.SettingKeySMTPPassword: "primary-password",
		service.SettingKeySMTPRelays:   storedEnc,
	})

	// 1. GET settings succeeds (no admin lockout) and masks the undecryptable password without leaking ciphertext.
	getRec := httptest.NewRecorder()
	getCtx, _ := gin.CreateTestContext(getRec)
	getCtx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/settings", nil)
	h.GetSettings(getCtx)
	require.Equal(t, http.StatusOK, getRec.Code)
	require.NotContains(t, getRec.Body.String(), atrest.Prefix)
	require.Contains(t, getRec.Body.String(), `"relay-broken"`)
	require.Contains(t, getRec.Body.String(), `"password_configured":true`)

	// 2. Updating an unrelated setting preserves the untouched undecryptable relay verbatim.
	rec := doUpdateSettings(t, h, map[string]any{
		"risk_control_enabled": true,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, storedEnc, repo.values[service.SettingKeySMTPRelays])

	// 3. Updating relay metadata on the same (host, port) without a new password preserves the opaque ciphertext.
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-broken",
				"name":     "Disabled Broken Renamed",
				"enabled":  false,
				"priority": 30,
				"weight":   1,
				"host":     "broken.example.test",
				"port":     587,
				"username": "u1",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, repo.values[service.SettingKeySMTPRelays], atrest.Prefix)
	require.NotContains(t, rec.Body.String(), atrest.Prefix)

	// 4. Changing host without a new password clears the opaque ciphertext (credential-origin binding).
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-broken",
				"name":     "Moved Broken",
				"enabled":  false,
				"priority": 30,
				"weight":   1,
				"host":     "other.example.test",
				"port":     587,
				"username": "u1",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, repo.values[service.SettingKeySMTPRelays], atrest.Prefix)

	// 5. Admin can repair the relay by supplying a new password.
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":       "relay-broken",
				"name":     "Repaired",
				"enabled":  true,
				"priority": 10,
				"weight":   1,
				"host":     "other.example.test",
				"port":     587,
				"username": "u1",
				"password": "fresh-working-password",
				"use_tls":  true,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	repaired, err := email.ParseSMTPRelaysStrict(repo.values[service.SettingKeySMTPRelays])
	require.NoError(t, err)
	require.Len(t, repaired, 1)
	require.Equal(t, "fresh-working-password", repaired[0].Password)
}

func doSMTPPost(t *testing.T, fn gin.HandlerFunc, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	fn(c)
	return rec
}

func TestUpdateAndTestCloudflareEmailRelay(t *testing.T) {
	email.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() {
		email.SetSMTPAllowPrivateTargetsForTest(false)
		email.SetCloudflareEmailAPIBaseURLForTest("")
	})

	const testToken = "cf-live-tok-123"
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10101,"message":"email.sending.error.authentication.unauthorized"}],"result":null}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/accounts/0123456789abcdef0123456789abcdef/email/sending/suppressions" {
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":[]}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/accounts/0123456789abcdef0123456789abcdef/email/sending/send" {
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<cf-1@example.test>","delivered":["admin@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer cfSrv.Close()
	email.SetCloudflareEmailAPIBaseURLForTest(cfSrv.URL)

	h, repo := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySiteName: "DemoRelay",
	})

	// 1. Reject invalid Cloudflare account_id.
	rec := doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":         "cf-1",
				"name":       "Cloudflare Email",
				"provider":   "cloudflare",
				"account_id": "../bad/path",
				"enabled":    true,
				"password":   testToken,
				"from":       "noreply@example.test",
			},
		},
	}, nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// 2. Save valid Cloudflare relay without requiring smtp host/port.
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":             "cf-1",
				"name":           "Cloudflare Email",
				"provider":       "cloudflare",
				"account_id":     "0123456789abcdef0123456789abcdef",
				"enabled":        true,
				"priority":       0,
				"weight":         1,
				"password":       testToken,
				"from":           "noreply@example.test",
				"from_name":      "DemoRelay",
				"max_per_minute": 20,
				"max_per_hour":   180,
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), testToken)
	require.Contains(t, rec.Body.String(), `"provider":"cloudflare"`)
	require.Contains(t, rec.Body.String(), `"password_configured":true`)

	// 3. Test connection reusing saved Cloudflare API token via relay_id.
	rec = doSMTPPost(t, h.TestSMTPConnection, "/api/v1/admin/settings/test-smtp", map[string]any{
		"relay_id":              "cf-1",
		"provider":              "cloudflare",
		"cloudflare_account_id": "0123456789abcdef0123456789abcdef",
	})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "Cloudflare Email Service connection successful")

	// 4. Reject test connection when account_id changes without supplying a new token.
	rec = doSMTPPost(t, h.TestSMTPConnection, "/api/v1/admin/settings/test-smtp", map[string]any{
		"relay_id":              "cf-1",
		"provider":              "cloudflare",
		"cloudflare_account_id": "fedcba9876543210fedcba9876543210",
	})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "Cloudflare API token is required")

	// 5. Send test email via saved Cloudflare relay.
	rec = doSMTPPost(t, h.SendTestEmail, "/api/v1/admin/settings/send-test-email", map[string]any{
		"relay_id":              "cf-1",
		"provider":              "cloudflare",
		"cloudflare_account_id": "0123456789abcdef0123456789abcdef",
		"email":                 "admin@example.test",
	})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "Test email sent successfully")

	// 6. Changing Cloudflare account_id on save without new token clears stored token (origin binding).
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":         "cf-1",
				"name":       "Cloudflare Email",
				"provider":   "cloudflare",
				"account_id": "fedcba9876543210fedcba9876543210",
				"enabled":    true,
				"from":       "noreply@example.test",
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	savedRelays := email.ParseSMTPRelays(repo.values[service.SettingKeySMTPRelays])
	require.Len(t, savedRelays, 1)
	require.Empty(t, savedRelays[0].Password)
	require.False(t, savedRelays[0].PasswordConfigured)
}

func TestUpdateSettings_CloudflareRelayRequiresFromUnlessPrimaryConfigured(t *testing.T) {
	// 1. No primary SMTP configured: enabled Cloudflare relay with empty `from` must be rejected.
	h, _ := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySiteName: "DemoRelay",
	})
	rec := doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":         "cf-no-from",
				"name":       "Cloudflare Missing From",
				"provider":   "cloudflare",
				"account_id": "0123456789abcdef0123456789abcdef",
				"enabled":    true,
				"password":   "cf-tok-001",
				"from":       "",
			},
		},
	}, nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), ".from is required")

	// 2. Disabled Cloudflare relay draft with empty `from` is still allowed.
	rec = doUpdateSettings(t, h, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":         "cf-draft",
				"name":       "Cloudflare Draft",
				"provider":   "cloudflare",
				"account_id": "0123456789abcdef0123456789abcdef",
				"enabled":    false,
				"password":   "cf-tok-001",
				"from":       "",
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)

	// 3. When primary SMTP host + from is configured, enabled Cloudflare relay may inherit primary `from`.
	hWithPrimary, _ := newSMTPTestHandler(t, map[string]string{
		service.SettingKeySMTPHost: "primary.example.test",
		service.SettingKeySMTPPort: "587",
		service.SettingKeySMTPFrom: "noreply@primary.example.test",
	})
	rec = doUpdateSettings(t, hWithPrimary, map[string]any{
		"smtp_relays": []map[string]any{
			{
				"id":         "cf-inherit-from",
				"name":       "Cloudflare Inherited From",
				"provider":   "cloudflare",
				"account_id": "0123456789abcdef0123456789abcdef",
				"enabled":    true,
				"password":   "cf-tok-002",
				"from":       "",
			},
		},
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
}
