package invoice

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestNormalizeBaseURL(t *testing.T) {
	got, err := NormalizeBaseURL("https://invoice.example.com/", false)
	require.NoError(t, err)
	require.Equal(t, "https://invoice.example.com", got)

	got, err = NormalizeBaseURL("https://invoice.example.com/api/v1/", false)
	require.NoError(t, err)
	require.Equal(t, "https://invoice.example.com", got)

	for _, bad := range []string{
		"",
		"http://invoice.example.com",
		"https://127.0.0.1",
		"https://localhost",
		"https://169.254.169.254",
		"https://user:pass@invoice.example.com",
		"https://invoice.example.com/custom/path",
		"https://invoice.example.com?foo=bar",
		"https://127.1",
	} {
		_, err := NormalizeBaseURL(bad, false)
		require.Error(t, err, "expected error for %q", bad)
	}
}

func TestClientEndpointsAndNoBodyRules(t *testing.T) {
	const testKey = "test-invoice-key"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer "+testKey, r.Header.Get("Authorization"))
		bodyBytes, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/options":
			require.Empty(t, bodyBytes)
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3,"6%":10,"13%":17},"tax_rates":{"default_normal":["EXEMPT","6%","13%"]},"processing_days":"2-3 个工作日","ai_enabled":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/balance":
			require.Empty(t, bodyBytes)
			_, _ = w.Write([]byte(`{"balance":"888.50","currency":"CNY"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			var req CreateInvoiceRequest
			require.NoError(t, json.Unmarshal(bodyBytes, &req))
			require.Equal(t, "INV_001", req.OrderID)
			require.Equal(t, "500.00", req.Amount)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"inv_123","request":{"order_id":"INV_001","buyer":{"name":"测试公司"},"amount":"500.00","item":"技术服务费"},"charge":"15.00","status":"QUEUED","downloadable":false,"refunded":false,"red_flush_status":"NONE"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices/INV_001/sync":
			require.Empty(t, bodyBytes, "sync must not send a request body")
			_, _ = w.Write([]byte(`{"id":"inv_123","request":{"order_id":"INV_001","buyer":{"name":"测试公司"},"amount":"500.00","item":"技术服务费"},"charge":"15.00","status":"COMPLETED","downloadable":true,"refunded":false,"red_flush_status":"NONE"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices/INV_001/cancel":
			require.Empty(t, bodyBytes, "cancel must not send a request body")
			_, _ = w.Write([]byte(`{"id":"inv_123","request":{"order_id":"INV_001","buyer":{"name":"测试公司"},"amount":"500.00","item":"技术服务费"},"charge":"15.00","status":"CANCELLED","downloadable":false,"refunded":true,"red_flush_status":"NONE"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/invoices/INV_001/download":
			require.Empty(t, bodyBytes)
			require.Equal(t, "pdf", r.URL.Query().Get("format"))
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="INV_001.pdf"`)
			_, _ = w.Write([]byte("%PDF-1.7-test"))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhook":
			var req SaveWebhookRequest
			require.NoError(t, json.Unmarshal(bodyBytes, &req))
			require.True(t, req.Enabled)
			_, _ = w.Write([]byte(`{"url":"https://hook.example.com/cb","enabled":true,"secret":"whsec_once"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/webhook/test":
			require.Empty(t, bodyBytes, "webhook test must not send a request body")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"queued":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices/INV_CONFLICT/sync":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"invoice_queued","message":"still queued"},"request_id":"req_1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := newClientWithPolicy(urlvalidator.OutboundPolicy{
		AllowPrivate:      true,
		AllowInsecureHTTP: true,
	})
	ctx := context.Background()

	opts, err := client.GetOptions(ctx, srv.URL, testKey)
	require.NoError(t, err)
	require.True(t, opts.Rates["EXEMPT"].Equal(decimal.NewFromInt(3)))
	require.Equal(t, []string{"EXEMPT", "6%", "13%"}, opts.TaxRates["default_normal"])

	bal, err := client.GetBalance(ctx, srv.URL, testKey)
	require.NoError(t, err)
	require.Equal(t, "888.50", bal.Balance)

	snap, err := client.CreateInvoice(ctx, srv.URL, testKey, CreateInvoiceRequest{
		OrderID: "INV_001",
		Buyer:   Buyer{Name: "测试公司"},
		Amount:  "500.00",
		Item:    "技术服务费",
	})
	require.NoError(t, err)
	require.Equal(t, StatusQueued, snap.Status)
	require.Equal(t, "15.00", snap.Charge)

	synced, err := client.SyncInvoice(ctx, srv.URL, testKey, "INV_001")
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, synced.Status)
	require.True(t, synced.Downloadable)

	cancelled, err := client.CancelInvoice(ctx, srv.URL, testKey, "INV_001")
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, cancelled.Status)
	require.True(t, cancelled.Refunded)

	dl, err := client.DownloadInvoice(ctx, srv.URL, testKey, "INV_001", "pdf")
	require.NoError(t, err)
	require.Equal(t, "application/pdf", dl.ContentType)
	require.Equal(t, []byte("%PDF-1.7-test"), dl.Data)

	wh, err := client.SaveWebhook(ctx, srv.URL, testKey, SaveWebhookRequest{URL: "https://hook.example.com/cb", Enabled: true})
	require.NoError(t, err)
	require.Equal(t, "whsec_once", wh.Secret)

	wt, err := client.TestWebhook(ctx, srv.URL, testKey)
	require.NoError(t, err)
	require.True(t, wt.Queued)

	_, err = client.SyncInvoice(ctx, srv.URL, testKey, "INV_CONFLICT")
	var ue *UpstreamError
	require.ErrorAs(t, err, &ue)
	require.Equal(t, http.StatusConflict, ue.StatusCode)
	require.Equal(t, "invoice_queued", ue.Code)
}

func TestVerifyWebhook(t *testing.T) {
	secret := "whsec_unit_test_secret"
	now := time.Unix(1795500100, 0)
	rawBody := []byte(`{"id":"evt_42","sequence":42,"type":"invoice.updated","created_at":1795500100,"data":{"id":"inv_1","status":"COMPLETED"}}`)
	ts := strconv.FormatInt(now.Unix()-30, 10)

	sign := func(sec, timestamp string, body []byte) string {
		m := hmac.New(sha256.New, []byte(sec))
		_, _ = m.Write([]byte(timestamp + "."))
		_, _ = m.Write(body)
		return "sha256=" + hex.EncodeToString(m.Sum(nil))
	}

	h := http.Header{}
	h.Set(HeaderWebhookID, "evt_42")
	h.Set(HeaderWebhookEvent, EventInvoiceUpdated)
	h.Set(HeaderWebhookTimestamp, ts)
	h.Set(HeaderWebhookSignature, sign(secret, ts, rawBody))

	evt, err := VerifyWebhook(h, rawBody, secret, now)
	require.NoError(t, err)
	require.Equal(t, "evt_42", evt.ID)
	require.Equal(t, int64(42), evt.Sequence)
	require.Equal(t, EventInvoiceUpdated, evt.Type)

	// Tampered body fails.
	_, err = VerifyWebhook(h, append(rawBody, ' '), secret, now)
	require.Error(t, err)

	// Expired timestamp fails.
	expiredTS := strconv.FormatInt(now.Unix()-301, 10)
	hExpired := h.Clone()
	hExpired.Set(HeaderWebhookTimestamp, expiredTS)
	hExpired.Set(HeaderWebhookSignature, sign(secret, expiredTS, rawBody))
	_, err = VerifyWebhook(hExpired, rawBody, secret, now)
	require.Error(t, err)

	// Event header mismatch fails.
	hMismatch := h.Clone()
	hMismatch.Set(HeaderWebhookEvent, EventInvoiceAccepted)
	_, err = VerifyWebhook(hMismatch, rawBody, secret, now)
	require.Error(t, err)
}

func TestSanitizeDownloadFileBlocksActiveContent(t *testing.T) {
	mt, fn := SanitizeDownloadFile("INV20261204", "pdf", "text/html; charset=utf-8")
	require.Equal(t, "application/pdf", mt)
	require.Equal(t, "INV20261204.pdf", fn)

	// SVG and HTML on original download must be downgraded to safe octet-stream.
	mt, fn = SanitizeDownloadFile("../evil\r\n.svg", "original", "image/svg+xml")
	require.Equal(t, "application/octet-stream", mt)
	require.Equal(t, "evilsvg.bin", fn)

	mt, fn = SanitizeDownloadFile("INV001", "original", "text/html; charset=utf-8")
	require.Equal(t, "application/octet-stream", mt)
	require.Equal(t, "INV001.bin", fn)

	// Allowed original types preserve safe MIME and extension.
	mt, fn = SanitizeDownloadFile("INV001", "original", "application/ofd; charset=binary")
	require.Equal(t, "application/ofd", mt)
	require.Equal(t, "INV001.ofd", fn)

	mt, fn = SanitizeDownloadFile("INV001", "original", "application/xml")
	require.Equal(t, "application/xml", mt)
	require.Equal(t, "INV001.xml", fn)
}

func TestUpstreamErrorIsDefiniteRejection(t *testing.T) {
	require.True(t, (&UpstreamError{StatusCode: http.StatusConflict, Code: "seller_capacity", Message: "no capacity"}).IsDefiniteRejection())
	require.True(t, (&UpstreamError{StatusCode: http.StatusConflict, Code: "insufficient_balance"}).IsDefiniteRejection())
	require.True(t, (&UpstreamError{StatusCode: http.StatusConflict, Code: "quota_exceeded"}).IsDefiniteRejection())
	require.True(t, (&UpstreamError{StatusCode: http.StatusBadRequest, Code: "invalid_param"}).IsDefiniteRejection())

	require.False(t, (&UpstreamError{StatusCode: http.StatusConflict, Code: "duplicate_order"}).IsDefiniteRejection())
	require.False(t, (&UpstreamError{StatusCode: http.StatusConflict, Code: ""}).IsDefiniteRejection())
	require.False(t, (&UpstreamError{StatusCode: http.StatusInternalServerError, Code: "internal"}).IsDefiniteRejection())
	require.False(t, (*UpstreamError)(nil).IsDefiniteRejection())
}
