//go:build unit

package admin

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type capturedSlogRecord struct {
	Message string
	Attrs   map[string]any
}

type testSlogCaptureHandler struct {
	mu      sync.Mutex
	records []capturedSlogRecord
}

func (h *testSlogCaptureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *testSlogCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, capturedSlogRecord{
		Message: r.Message,
		Attrs:   attrs,
	})
	h.mu.Unlock()
	return nil
}

func (h *testSlogCaptureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *testSlogCaptureHandler) WithGroup(string) slog.Handler      { return h }

func (h *testSlogCaptureHandler) invoiceAuditChangedList() [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [][]string
	for _, rec := range h.records {
		if rec.Message == "invoice settings updated" {
			if changed, ok := rec.Attrs["changed"].([]string); ok {
				out = append(out, changed)
			}
		}
	}
	return out
}

func (h *testSlogCaptureHandler) reset() {
	h.mu.Lock()
	h.records = nil
	h.mu.Unlock()
}

type hookableSettingRepo struct {
	*settingHandlerRepoStub
	onSetMultiple func(settings map[string]string)
}

func (r *hookableSettingRepo) SetMultiple(ctx context.Context, settings map[string]string) error {
	if err := r.settingHandlerRepoStub.SetMultiple(ctx, settings); err != nil {
		return err
	}
	if r.onSetMultiple != nil {
		r.onSetMultiple(settings)
	}
	return nil
}

func TestUpdateSettings_InvoiceAuditSnapshotAndWhitespaceSecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origLogger := slog.Default()
	capture := &testSlogCaptureHandler{}
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() {
		slog.SetDefault(origLogger)
	})

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("stored-api-key", encKey)
	require.NoError(t, err)
	encWebhookSecret, err := payment.EncryptProviderConfig("stored-wh-secret", encKey)
	require.NoError(t, err)

	baseRepo := &settingHandlerRepoStub{
		values: map[string]string{
			service.SettingKeySiteName:                   "Before Site",
			invoice.SettingKeyInvoiceEnabled:             "true",
			invoice.SettingKeyInvoiceAPIBaseURL:          "https://invoice.example.com",
			invoice.SettingKeyInvoiceAPIKey:              encAPIKey,
			invoice.SettingKeyInvoiceWebhookSecret:       encWebhookSecret,
			invoice.SettingKeyInvoiceFeeSurchargePercent: "1",
			invoice.SettingKeyInvoiceDefaultItem:         "技术服务费",
			invoice.SettingKeyInvoiceMinAmountCNY:        "0.01",
		},
	}
	repo := &hookableSettingRepo{settingHandlerRepoStub: baseRepo}
	settingSvc := service.NewSettingService(repo, &config.Config{Default: config.DefaultConfig{UserConcurrency: 5}})
	invSvc := service.NewInvoiceService(&adminInvoiceRepoStub{}, repo, settingSvc, nil, nil, encKey)

	h := NewSettingHandler(settingSvc, nil, nil, nil, nil, nil, nil)
	h.SetInvoiceService(invSvc)

	authPrepare := func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 42})
		c.Set(string(middleware.ContextKeyUserRole), "admin")
	}

	// 1. Whitespace-only invoice_api_key and invoice_webhook_secret with no real value change
	// MUST NOT emit an invoice secret audit entry and MUST preserve existing encrypted secrets.
	rec1 := doUpdateSettings(t, h, map[string]any{
		"invoice_api_key":        "   \t  ",
		"invoice_webhook_secret": "  \n ",
		"invoice_default_item":   "技术服务费",
	}, authPrepare)
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	require.Empty(t, capture.invoiceAuditChangedList(), "whitespace-only secrets must not produce audit log")
	require.Equal(t, encAPIKey, baseRepo.values[invoice.SettingKeyInvoiceAPIKey])
	require.Equal(t, encWebhookSecret, baseRepo.values[invoice.SettingKeyInvoiceWebhookSecret])

	// 2. Invalid invoice patch (3-decimal surcharge) MUST fail fast in ValidateConfigUpdate
	// BEFORE mutating unrelated general settings (site_name).
	capture.reset()
	recInvalid := doUpdateSettings(t, h, map[string]any{
		"site_name":                     "ShouldNotBeCommitted",
		"invoice_fee_surcharge_percent": 1.234,
	}, authPrepare)
	require.Equal(t, http.StatusBadRequest, recInvalid.Code)
	require.Equal(t, "Before Site", baseRepo.values[service.SettingKeySiteName])
	require.Empty(t, capture.invoiceAuditChangedList())

	// 3. Lock-consistent before/after audit snapshot:
	// Simulate another admin updating invoice_fee_surcharge_percent to "2.5" between
	// ValidateConfigUpdate and UpdateConfigWithAuditSnapshot (during general settings commit).
	// UpdateConfigWithAuditSnapshot captures before=(2.5, "技术服务费") under lock,
	// so sending surcharge=2.5 + default_item="技术咨询费" must audit ONLY "invoice_default_item"
	// (not a false surcharge diff from an unlocked pre-read).
	capture.reset()
	var simulatedConcurrentOnce sync.Once
	repo.onSetMultiple = func(settings map[string]string) {
		if _, isGeneralWrite := settings[service.SettingKeySiteName]; isGeneralWrite {
			simulatedConcurrentOnce.Do(func() {
				baseRepo.values[invoice.SettingKeyInvoiceFeeSurchargePercent] = "2.5"
			})
		}
	}

	recConcurrent := doUpdateSettings(t, h, map[string]any{
		"site_name":                     "After Site",
		"invoice_fee_surcharge_percent": 2.5,
		"invoice_default_item":          "技术咨询费",
		"invoice_api_key":               "   ",
	}, authPrepare)
	require.Equal(t, http.StatusOK, recConcurrent.Code, recConcurrent.Body.String())
	require.Equal(t, "After Site", baseRepo.values[service.SettingKeySiteName])

	auditBatches := capture.invoiceAuditChangedList()
	require.Len(t, auditBatches, 1)
	require.Equal(t, []string{"invoice_default_item"}, auditBatches[0])

	// 4. Auto-approve switch and max amount round-trip + audit logging + invalid cap pre-validation.
	capture.reset()
	recInvalidAuto := doUpdateSettings(t, h, map[string]any{
		"site_name":                           "MustNotSave",
		"invoice_auto_approve_max_amount_cny": -5,
	}, authPrepare)
	require.Equal(t, http.StatusBadRequest, recInvalidAuto.Code)
	require.Equal(t, "After Site", baseRepo.values[service.SettingKeySiteName])
	require.Empty(t, capture.invoiceAuditChangedList())

	recAuto := doUpdateSettings(t, h, map[string]any{
		"invoice_auto_approve_enabled":        true,
		"invoice_auto_approve_max_amount_cny": 500.5,
	}, authPrepare)
	require.Equal(t, http.StatusOK, recAuto.Code, recAuto.Body.String())
	require.Equal(t, "true", baseRepo.values[invoice.SettingKeyInvoiceAutoApproveEnabled])
	require.Equal(t, "500.50", baseRepo.values[invoice.SettingKeyInvoiceAutoApproveMaxAmountCNY])
	require.Contains(t, recAuto.Body.String(), `"invoice_auto_approve_enabled":true`)
	require.Contains(t, recAuto.Body.String(), `"invoice_auto_approve_max_amount_cny":500.5`)
	autoAudit := capture.invoiceAuditChangedList()
	require.Len(t, autoAudit, 1)
	require.Equal(t, []string{"invoice_auto_approve_enabled", "invoice_auto_approve_max_amount_cny"}, autoAudit[0])
}
