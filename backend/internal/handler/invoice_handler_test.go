//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWriteSafeInvoiceDownloadHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	writeSafeInvoiceDownload(c, `INV20261204";evil\r\n`, "pdf", "application/pdf", []byte("%PDF-1.7"))

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	varyJoined := strings.Join(w.Header().Values("Vary"), ", ")
	require.Contains(t, varyJoined, "Authorization")
	require.Contains(t, varyJoined, "Cookie")
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "default-src 'none'; sandbox", w.Header().Get("Content-Security-Policy"))
	require.Equal(t, `attachment; filename="INV20261204evilrn.pdf"`, w.Header().Get("Content-Disposition"))
	require.Equal(t, "application/pdf", w.Header().Get("Content-Type"))
	require.Equal(t, "%PDF-1.7", w.Body.String())

	// Active SVG/HTML MIME on original format must be downgraded to application/octet-stream.
	wSVG := httptest.NewRecorder()
	cSVG, _ := gin.CreateTestContext(wSVG)
	writeSafeInvoiceDownload(cSVG, "INV20261204", "original", "image/svg+xml", []byte("<svg/>"))
	require.Equal(t, "application/octet-stream", wSVG.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="INV20261204.bin"`, wSVG.Header().Get("Content-Disposition"))
}

func TestInvoiceWebhookRejectsInvalidAndAcceptsSignedTestEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encSecret, err := payment.EncryptProviderConfig("whsec_handler_test", encKey)
	require.NoError(t, err)

	settingRepo := &stubInvoiceSettingRepo{
		vals: map[string]string{
			service.SettingKeyInvoiceWebhookSecret: encSecret,
		},
	}
	invSvc := service.NewInvoiceService(nil, settingRepo, nil, nil, nil, encKey)
	wh := NewPaymentWebhookHandler(nil, nil)
	wh.SetInvoiceService(invSvc)

	r := gin.New()
	r.POST("/api/v1/payment/webhook/invoice", wh.InvoiceWebhook)

	rawBody := []byte(`{"id":"evt_test_1","sequence":1,"type":"webhook.test","created_at":1795500100,"data":{"message":"Webhook connection test"}}`)

	// Unsigned request -> 401
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/payment/webhook/invoice", bytes.NewReader(rawBody))
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	require.Equal(t, http.StatusUnauthorized, wBad.Code)

	// Properly signed request -> 204 No Content
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte("whsec_handler_test"))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(rawBody)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/payment/webhook/invoice", bytes.NewReader(rawBody))
	reqOK.Header.Set(invoice.HeaderWebhookID, "evt_test_1")
	reqOK.Header.Set(invoice.HeaderWebhookEvent, invoice.EventWebhookTest)
	reqOK.Header.Set(invoice.HeaderWebhookTimestamp, ts)
	reqOK.Header.Set(invoice.HeaderWebhookSignature, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusNoContent, wOK.Code)
}

func TestPreviewInvoiceMarksSkipAudit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ph := NewPaymentHandler(nil, nil)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/payment/invoices/preview", bytes.NewBufferString(`{}`))
	ph.PreviewInvoice(c)

	require.True(t, middleware2.IsAuditSkipped(c))
}

type stubInvoiceSettingRepo struct {
	vals map[string]string
}

func (s *stubInvoiceSettingRepo) Get(_ context.Context, key string) (*service.Setting, error) {
	v, ok := s.vals[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: v}, nil
}

func (s *stubInvoiceSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := s.vals[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}

func (s *stubInvoiceSettingRepo) Set(_ context.Context, key, value string) error {
	s.vals[key] = value
	return nil
}

func (s *stubInvoiceSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *stubInvoiceSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		s.vals[k] = v
	}
	return nil
}

func (s *stubInvoiceSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	return s.vals, nil
}

func (s *stubInvoiceSettingRepo) Delete(_ context.Context, key string) error {
	delete(s.vals, key)
	return nil
}
