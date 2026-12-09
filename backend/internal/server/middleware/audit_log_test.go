package middleware

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestDeriveAuditAction(t *testing.T) {
	cases := []struct {
		method string
		path   string
		want   string
	}{
		{"PUT", "/api/v1/admin/accounts/:id", "admin.accounts.update"},
		{"POST", "/api/v1/admin/accounts", "admin.accounts.create"},
		{"DELETE", "/api/v1/admin/backups/:id", "admin.backups.delete"},
		{"GET", "/api/v1/admin/users/:id/api-keys", "admin.users.api_keys.read"},
		{"GET", "/api/v1/admin/accounts/:id/credential", "admin.accounts.credential.read"},
		{"POST", "/api/v1/admin/redeem-codes/batch", "admin.redeem_codes.batch.create"},
	}
	for _, tc := range cases {
		if got := deriveAuditAction(tc.method, tc.path); got != tc.want {
			t.Fatalf("deriveAuditAction(%q, %q) = %q, want %q", tc.method, tc.path, got, tc.want)
		}
	}
}

type auditCaptureRepository struct {
	mu   sync.Mutex
	logs []*service.AuditLog
}

func (r *auditCaptureRepository) BatchInsert(_ context.Context, logs []*service.AuditLog) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, logs...)
	return int64(len(logs)), nil
}
func (r *auditCaptureRepository) Insert(_ context.Context, log *service.AuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, log)
	return nil
}
func (r *auditCaptureRepository) List(context.Context, *service.AuditLogFilter) (*service.AuditLogList, error) {
	return &service.AuditLogList{}, nil
}
func (r *auditCaptureRepository) GetByID(context.Context, int64) (*service.AuditLog, error) {
	return nil, service.ErrAuditLogNotFound
}
func (r *auditCaptureRepository) Count(context.Context) (int64, error) { return 0, nil }
func (r *auditCaptureRepository) TruncateAll(context.Context) error    { return nil }
func (r *auditCaptureRepository) DeleteBefore(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func TestPromptAuditAdminOperationsUseOmittedBodiesAndAllowlistedDetails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repository := &auditCaptureRepository{}
	auditService := service.NewAuditLogService(repository, nil)
	auditService.Start()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 77})
		c.Set(string(ContextKeyUserRole), "admin")
		c.Next()
	})
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(auditService)))
	router.PUT("/api/v1/admin/prompt-audit/config", func(c *gin.Context) {
		SetAuditExtra(c, map[string]any{
			"result": "failed", "error_code": "prompt_audit_config_conflict", "config_version": int64(9),
			"token": "audit-canary-secret", "raw_prompt": "audit-canary-prompt", "nested": map[string]any{"unsafe": true},
		})
		c.JSON(http.StatusConflict, gin.H{"ok": false})
	})
	router.POST("/api/v1/admin/prompt-audit/endpoints/probe", func(c *gin.Context) {
		SetAuditExtra(c, map[string]any{
			"result": "success", "guard_endpoint_id": "guard-1", "http_status": 200,
			"latency_ms": 12, "token_applied": true,
		})
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodPut, "/api/v1/admin/prompt-audit/config", bytes.NewBufferString(`{"expected_config_version":8,"token":"audit-canary-secret"}`)),
		httptest.NewRequest(http.MethodPost, "/api/v1/admin/prompt-audit/endpoints/probe", bytes.NewBufferString(`{"endpoint":{"token":"audit-canary-secret"}}`)),
	} {
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
	}
	auditService.Stop()

	repository.mu.Lock()
	logs := append([]*service.AuditLog(nil), repository.logs...)
	repository.mu.Unlock()
	require.Len(t, logs, 2)

	byAction := make(map[string]*service.AuditLog, len(logs))
	for _, entry := range logs {
		byAction[entry.Action] = entry
		require.Equal(t, "<credential-bearing body omitted>", entry.RequestBody)
		require.NotContains(t, entry.RequestBody, "audit-canary")
		require.NotContains(t, entry.Extra, "token")
		require.NotContains(t, entry.Extra, "raw_prompt")
		require.NotContains(t, entry.Extra, "nested")
	}

	config := byAction["admin.prompt_audit.config.update"]
	require.NotNil(t, config)
	require.Equal(t, http.StatusConflict, config.StatusCode)
	require.Equal(t, "failed", config.Extra["result"])
	require.Equal(t, "prompt_audit_config_conflict", config.Extra["error_code"])
	require.EqualValues(t, 9, config.Extra["config_version"])

	probe := byAction["admin.prompt_audit.endpoint.probe"]
	require.NotNil(t, probe)
	require.Equal(t, http.StatusOK, probe.StatusCode)
	require.Equal(t, "success", probe.Extra["result"])
	require.Equal(t, "guard-1", probe.Extra["guard_endpoint_id"])
	require.Equal(t, true, probe.Extra["token_applied"])
}

func TestPromptAuditMutationAuditRoutesHaveStableActionsAndOmitBodies(t *testing.T) {
	expected := map[string]string{
		"PUT /api/v1/admin/prompt-audit/config":                   "admin.prompt_audit.config.update",
		"POST /api/v1/admin/prompt-audit/endpoints/probe":         "admin.prompt_audit.endpoint.probe",
		"DELETE /api/v1/admin/prompt-audit/events/:id":            "admin.prompt_audit.event.delete",
		"POST /api/v1/admin/prompt-audit/events/batch-delete":     "admin.prompt_audit.events.batch_delete",
		"POST /api/v1/admin/prompt-audit/events/delete-preview":   "admin.prompt_audit.events.delete_preview",
		"POST /api/v1/admin/prompt-audit/events/delete-by-filter": "admin.prompt_audit.events.filter_delete",
	}
	for route, action := range expected {
		require.Equal(t, action, auditActionOverrides[route])
		_, omitted := auditBodyOmittedRoutes[route]
		require.Truef(t, omitted, "%s must not persist its credential or confirmation-bearing body", route)
	}
}

func TestPasskeyLoginAuditUsesCanonicalLoginActionAndOmitsCredentialBody(t *testing.T) {
	route := "POST /api/v1/auth/passkey/login/finish"
	require.Equal(t, service.AuditActionLogin, auditActionOverrides[route])
	require.Contains(t, auditBodyOmittedRoutes, route)
}

func TestCryptoMnemonicExportAuditOmitsBodyAndTotpValue(t *testing.T) {
	route := "POST /api/v1/admin/crypto/wallet/export-mnemonics"
	require.Equal(t, "admin.crypto.wallet.mnemonics.export", auditActionOverrides[route])
	require.Contains(t, auditBodyOmittedRoutes, route)
	require.Equal(t, "admin.crypto.deposits.export", auditSensitiveReads["GET /api/v1/admin/crypto/deposits.csv"])

	gin.SetMode(gin.TestMode)
	router := gin.New()
	capture := &auditCaptureRepository{}
	audit := service.NewAuditLogService(capture, nil)
	audit.Start()
	router.Use(func(c *gin.Context) {
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 88})
		c.Set(string(ContextKeyUserRole), service.RoleAdmin)
		c.Next()
	})
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
	router.POST("/api/v1/admin/crypto/wallet/export-mnemonics", func(c *gin.Context) {
		c.Status(http.StatusServiceUnavailable)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/crypto/wallet/export-mnemonics", bytes.NewBufferString(`{"passphrase":"audit-secret-passphrase"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Crypto-TOTP", "654321")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	audit.Stop()
	require.Len(t, capture.logs, 1)
	require.Equal(t, "<credential-bearing body omitted>", capture.logs[0].RequestBody)
	require.NotContains(t, capture.logs[0].CredentialMasked, "654321")
	require.NotContains(t, capture.logs[0].RequestBody, "audit-secret-passphrase")
}

func TestUserBarkAuditOmitsDeviceKeyBody(t *testing.T) {
	route := "PUT /api/v1/user/bark"
	require.Contains(t, auditBodyOmittedRoutes, route)
	capture := &auditCaptureRepository{}
	audit := service.NewAuditLogService(capture, nil)
	audit.Start()
	router := gin.New()
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
	const deviceKey = "audit-device-key-fixture"
	router.PUT("/api/v1/user/bark", func(c *gin.Context) {
		var body struct {
			DeviceKey string `json:"device_key"`
		}
		require.NoError(t, c.ShouldBindJSON(&body))
		require.Equal(t, deviceKey, body.DeviceKey)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/user/bark", bytes.NewBufferString(`{"device_key":"`+deviceKey+`","notify_enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bark-TOTP", "654321")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	audit.Stop()
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, capture.logs, 1)
	require.Equal(t, "<credential-bearing body omitted>", capture.logs[0].RequestBody)
	require.NotContains(t, capture.logs[0].RequestBody, deviceKey)
	require.Equal(t, "x-bark-totp <redacted>", capture.logs[0].CredentialMasked)
}

func TestUserNotifyChannelAuditOmitsWebhookBody(t *testing.T) {
	route := "PUT /api/v1/user/notify-channels/:channel"
	require.Contains(t, auditBodyOmittedRoutes, route)
	capture := &auditCaptureRepository{}
	audit := service.NewAuditLogService(capture, nil)
	audit.Start()
	router := gin.New()
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
	const hookURL = "https://open.feishu.cn/open-apis/bot/v2/hook/audit-webhook-secret"
	router.PUT("/api/v1/user/notify-channels/:channel", func(c *gin.Context) {
		var body struct {
			WebhookURL string `json:"webhook_url"`
		}
		require.NoError(t, c.ShouldBindJSON(&body))
		require.Equal(t, hookURL, body.WebhookURL)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/user/notify-channels/feishu", bytes.NewBufferString(`{"webhook_url":"`+hookURL+`","secret":"signing-secret-val","enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	audit.Stop()
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, capture.logs, 1)
	require.Equal(t, "<credential-bearing body omitted>", capture.logs[0].RequestBody)
	require.NotContains(t, capture.logs[0].RequestBody, "audit-webhook-secret")
	require.NotContains(t, capture.logs[0].RequestBody, "signing-secret-val")
}

func TestTotpServerAuthorizationAuditOmitsCredentialBody(t *testing.T) {
	capture := &auditCaptureRepository{}
	audit := service.NewAuditLogService(capture, nil)
	audit.Start()
	router := gin.New()
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
	router.POST("/api/v1/user/totp/disable", func(c *gin.Context) {
		c.Status(http.StatusForbidden)
	})
	code := strings.Repeat("a", 64)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/disable",
		strings.NewReader(`{"server_authorization_code":"`+code+`"}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(httptest.NewRecorder(), request)
	audit.Stop()
	require.Len(t, capture.logs, 1)
	require.Equal(t, "<credential-bearing body omitted>", capture.logs[0].RequestBody)
	require.NotContains(t, capture.logs[0].RequestBody, code)
}

func TestCryptoRPCSecretsNeverEnterAuditBodies(t *testing.T) {
	for _, endpoint := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/admin/crypto/wallet/initialize"},
		{http.MethodPut, "/api/v1/admin/crypto/config"},
		{http.MethodPost, "/api/v1/admin/crypto/rpc/test"},
		{http.MethodPost, "/api/v1/admin/crypto/rpc/auto-pick"},
	} {
		t.Run(endpoint.path, func(t *testing.T) {
			capture := &auditCaptureRepository{}
			audit := service.NewAuditLogService(capture, nil)
			audit.Start()
			router := gin.New()
			router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
			router.Handle(endpoint.method, endpoint.path, func(c *gin.Context) {
				c.Status(http.StatusOK)
			})
			body := `{"rpc":{"bsc":"https://provider.example/secret-canary?apiKey=audit-canary"}}`
			req := httptest.NewRequest(endpoint.method, endpoint.path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(httptest.NewRecorder(), req)
			audit.Stop()
			require.Len(t, capture.logs, 1)
			require.Equal(t, "<credential-bearing body omitted>", capture.logs[0].RequestBody)
			require.NotContains(t, capture.logs[0].RequestBody, "canary")
		})
	}
}

func TestCryptoTestModeAuditsWritesOnlyWhenWriteEnabled(t *testing.T) {
	for _, writable := range []bool{false, true} {
		t.Run(fmt.Sprintf("write_enabled_%t", writable), func(t *testing.T) {
			t.Setenv("CRYPTO_ADMIN_TEST_MODE", "true")
			t.Setenv("CRYPTO_ADMIN_TEST_WRITE_ENABLED", strconv.FormatBool(writable))
			capture := &auditCaptureRepository{}
			audit := service.NewAuditLogService(capture, nil)
			audit.Start()
			router := gin.New()
			router.Use(gin.HandlerFunc(NewAuditLogMiddleware(audit)))
			router.PUT("/api/v1/admin/crypto/config", func(c *gin.Context) {
				c.Status(http.StatusOK)
			})
			request := httptest.NewRequest(http.MethodPut, "/api/v1/admin/crypto/config",
				strings.NewReader(`{"rpc":{"bsc":"https://rpc.example/credential-fixture"}}`))
			request.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			audit.Stop()
			require.Equal(t, http.StatusOK, recorder.Code)
			if !writable {
				require.Empty(t, capture.logs)
				return
			}
			require.Len(t, capture.logs, 1)
			require.Equal(t, "<credential-bearing body omitted>", capture.logs[0].RequestBody)
			require.NotContains(t, capture.logs[0].RequestBody, "credential-fixture")
		})
	}
}

// Ollama 会话保存的请求体整体就是浏览器 Cookie 明文，键级脱敏清单曾漏掉裸键
// "session"，必须走整体不入库路径，防止会话凭证长期留存在 audit_logs。
func TestOllamaCloudUsageSessionRouteOmitsAuditBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.Contains(t, auditBodyOmittedRoutes, "PUT /api/v1/admin/accounts/:id/ollama-cloud-usage/session")

	repository := &auditCaptureRepository{}
	auditService := service.NewAuditLogService(repository, nil)
	auditService.Start()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 77})
		c.Set(string(ContextKeyUserRole), "admin")
		c.Next()
	})
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(auditService)))
	router.PUT("/api/v1/admin/accounts/:id/ollama-cloud-usage/session", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	request := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/7/ollama-cloud-usage/session",
		bytes.NewBufferString(`{"session":"wos-session=audit-canary-cookie; __Secure-authjs.session-token.0=audit-canary-shard"}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)
	auditService.Stop()

	repository.mu.Lock()
	logs := append([]*service.AuditLog(nil), repository.logs...)
	repository.mu.Unlock()
	require.Len(t, logs, 1)
	require.Equal(t, "<credential-bearing body omitted>", logs[0].RequestBody)
	require.NotContains(t, logs[0].RequestBody, "audit-canary")
}

func TestZeroOutputDiagnosticReadIsAudited(t *testing.T) {
	const route = "GET /api/v1/admin/usage/:id/zero-output-diagnostic"
	require.Equal(t, "admin.usage.read_zero_output_diagnostic", auditSensitiveReads[route])

	gin.SetMode(gin.TestMode)
	repository := &auditCaptureRepository{}
	auditService := service.NewAuditLogService(repository, nil)
	auditService.Start()
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyUser), AuthSubject{UserID: PrimaryAdminUserID})
		c.Set(string(ContextKeyUserRole), service.RoleAdmin)
		c.Next()
	})
	router.Use(gin.HandlerFunc(NewAuditLogMiddleware(auditService)))
	router.GET("/api/v1/admin/usage/:id/zero-output-diagnostic", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"code": 0})
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/usage/613074372/zero-output-diagnostic", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	auditService.Stop()

	repository.mu.Lock()
	logs := append([]*service.AuditLog(nil), repository.logs...)
	repository.mu.Unlock()
	require.Len(t, logs, 1)
	require.Equal(t, "admin.usage.read_zero_output_diagnostic", logs[0].Action)
}
