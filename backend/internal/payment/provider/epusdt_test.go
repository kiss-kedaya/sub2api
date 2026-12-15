//go:build unit

package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

const epusdtTestSecret = "test-epusdt-secret"

func newTestEPUSDT(t *testing.T, server *httptest.Server) *EPUSDT {
	t.Helper()
	prov, err := NewEPUSDT("test", map[string]string{
		"pid":       "1000",
		"secretKey": epusdtTestSecret,
		"apiBase":   "https://ep.example.test",
		"notifyUrl": "https://shop.example.test/api/v1/payments/callback",
		"returnUrl": "https://shop.example.test",
		"token":     "USDT",
		"network":   "bsc",
		"currency":  "CNY",
	})
	require.NoError(t, err)
	prov.config["apiBase"] = server.URL
	prov.outboundPolicy = urlvalidator.OutboundPolicy{AllowPrivate: true, AllowInsecureHTTP: false}
	client := server.Client()
	client.CheckRedirect = prov.httpClient.CheckRedirect
	prov.httpClient = client
	return prov
}

func TestNewEPUSDTValidatesHTTPSConfig(t *testing.T) {
	_, err := NewEPUSDT("test", map[string]string{
		"pid":       "1000",
		"secretKey": epusdtTestSecret,
		"apiBase":   "http://ep.example.test",
		"notifyUrl": "https://shop.example.test/callback",
		"returnUrl": "https://shop.example.test",
		"token":     "USDT",
		"network":   "bsc",
		"currency":  "CNY",
	})
	require.ErrorContains(t, err, "HTTPS")
}

func TestEPUSDTCreatePaymentSignsPayloadAndReturnsRedirect(t *testing.T) {
	var received map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, epusdtCreatePath, r.URL.Path)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &received))
		require.Equal(t, "1000", received["pid"])
		require.Equal(t, "order-123", received["order_id"])
		require.Equal(t, "CNY", received["currency"])
		require.Equal(t, "USDT", received["token"])
		require.Equal(t, "bsc", received["network"])
		require.Equal(t, float64(12.34), received["amount"])
		require.Equal(t, expectedEPUSDTSignature(received, epusdtTestSecret), received["signature"])
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"trade-123","order_id":"order-123","amount":12.34,"payment_url":"/pay/trade-123"}}`))
	}))
	defer server.Close()

	prov := newTestEPUSDT(t, server)
	resp, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
		OrderID:   "order-123",
		Amount:    "12.34",
		Subject:   "充值",
		ReturnURL: "https://shop.example.test/payment/result?order_id=123&status=success",
	})
	require.NoError(t, err)
	require.Equal(t, "trade-123", resp.TradeNo)
	require.Equal(t, server.URL+"/pay/trade-123", resp.PayURL)
	require.Equal(t, "CNY", resp.Currency)
	require.Equal(t, payment.CreatePaymentResultOrderCreated, resp.ResultType)
	require.Equal(t, "https://shop.example.test/payment/result?order_id=123&status=success", received["redirect_url"])
}

func TestEPUSDTCanonicalizesHTTPReturnURL(t *testing.T) {
	var received map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &received))
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"trade-http","order_id":"order-http","payment_url":"/pay/trade-http"}}`))
	}))
	defer server.Close()
	prov := newTestEPUSDT(t, server)
	_, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
		OrderID:   "order-http",
		Amount:    "1",
		ReturnURL: "http://shop.example.test/payment/result",
	})
	require.NoError(t, err)
	require.Equal(t, "https://shop.example.test/payment/result", received["redirect_url"])
}

func TestEPUSDTRejectsUntrustedReturnURL(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"trade-123","order_id":"order-123","payment_url":"/pay/trade-123"}}`))
	}))
	defer server.Close()
	prov := newTestEPUSDT(t, server)
	_, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
		OrderID:   "order-123",
		Amount:    "1",
		ReturnURL: "https://evil.example.test/payment/result?status=success",
	})
	require.ErrorContains(t, err, "host mismatch")
}

func TestEPUSDTQueryOrderMapsStatuses(t *testing.T) {
	statuses := map[string]int{"pending": 1, "paid": 2, "expired": 3, "selection": 4}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := 1
		switch r.URL.Path {
		case epusdtStatusPath + "paid":
			status = 2
		case epusdtStatusPath + "expired":
			status = 3
		case epusdtStatusPath + "selection":
			status = 4
		}
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"` + strings.TrimPrefix(r.URL.Path, epusdtStatusPath) + `","status":` + string(rune('0'+status)) + `}}`))
	}))
	defer server.Close()
	prov := newTestEPUSDT(t, server)

	for name, wantStatus := range statuses {
		resp, err := prov.QueryOrder(context.Background(), name)
		require.NoError(t, err, name)
		require.Equal(t, "1000", resp.Metadata["pid"])
		require.Equal(t, "CNY", resp.Metadata["currency"])
		switch wantStatus {
		case 1, 4:
			require.Equal(t, payment.ProviderStatusPending, resp.Status)
		case 2:
			require.Equal(t, payment.ProviderStatusPaid, resp.Status)
			require.Zero(t, resp.Amount)
		case 3:
			require.Equal(t, payment.ProviderStatusFailed, resp.Status)
		}
	}
}

func TestEPUSDTQueryOrderParsesOptionalAmount(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"paid-amt","status":2,"amount":19.5}}`))
	}))
	defer server.Close()
	prov := newTestEPUSDT(t, server)

	resp, err := prov.QueryOrder(context.Background(), "paid-amt")
	require.NoError(t, err)
	require.Equal(t, payment.ProviderStatusPaid, resp.Status)
	require.InDelta(t, 19.5, resp.Amount, 1e-9)
	require.Equal(t, "CNY", resp.Metadata["currency"])
	require.Equal(t, "1000", resp.Metadata["pid"])
}

func TestEPUSDTVerifyNotificationBindsPIDAndSignature(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	prov := newTestEPUSDT(t, server)

	payload := map[string]any{
		"pid": "1000", "trade_id": "trade-123", "order_id": "order-123",
		"amount": 12.34, "token": "USDT", "status": 2,
		"block_transaction_id": "0xabc",
	}
	payload["signature"] = expectedEPUSDTSignature(payload, epusdtTestSecret)
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	notification, err := prov.VerifyNotification(context.Background(), string(body), nil)
	require.NoError(t, err)
	require.Equal(t, "trade-123", notification.TradeNo)
	require.Equal(t, "order-123", notification.OrderID)
	require.Equal(t, payment.NotificationStatusSuccess, notification.Status)
	require.Equal(t, "1000", notification.Metadata["pid"])
	require.Equal(t, "CNY", notification.Metadata["currency"])
	require.NotContains(t, notification.RawData, epusdtTestSecret)
	require.NotContains(t, notification.RawData, "0xabc")

	// When webhook payload carries an explicit currency field, metadata must propagate it uppercased.
	payloadWithCurrency := map[string]any{
		"pid": "1000", "trade_id": "trade-usd", "order_id": "order-usd",
		"amount": 12.34, "token": "USDT", "currency": "usd", "status": 2,
	}
	payloadWithCurrency["signature"] = expectedEPUSDTSignature(payloadWithCurrency, epusdtTestSecret)
	bodyWithCurrency, err := json.Marshal(payloadWithCurrency)
	require.NoError(t, err)
	notificationUSD, err := prov.VerifyNotification(context.Background(), string(bodyWithCurrency), nil)
	require.NoError(t, err)
	require.Equal(t, "1000", notificationUSD.Metadata["pid"])
	require.Equal(t, "USD", notificationUSD.Metadata["currency"])

	payload["pid"] = "9999"
	body, err = json.Marshal(payload)
	require.NoError(t, err)
	_, err = prov.VerifyNotification(context.Background(), string(body), nil)
	require.ErrorContains(t, err, "pid mismatch")

	payload["pid"] = "1000"
	payload["signature"] = strings.Repeat("0", sha256.Size*2)
	body, err = json.Marshal(payload)
	require.NoError(t, err)
	_, err = prov.VerifyNotification(context.Background(), string(body), nil)
	require.ErrorContains(t, err, "signature mismatch")
}

func TestEPUSDTRejectsUntrustedPaymentURLAndRefund(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"trade-123","order_id":"order-123","payment_url":"https://evil.example.test/pay"}}`))
	}))
	defer server.Close()
	prov := newTestEPUSDT(t, server)
	_, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "order-123", Amount: "1"})
	require.ErrorContains(t, err, "host mismatch")
	_, err = prov.Refund(context.Background(), payment.RefundRequest{TradeNo: "trade-123"})
	require.ErrorContains(t, err, "not supported")
}

func TestNewEPUSDTRejectsPrivateAPIBase(t *testing.T) {
	cases := []string{
		"https://127.0.0.1:8443",
		"https://169.254.169.254",
		"https://10.0.0.1",
		"https://100.100.100.200",
		"https://localhost",
		"https://[::1]",
		"https://user:pass@ep.example.test",
	}
	for _, apiBase := range cases {
		_, err := NewEPUSDT("test", map[string]string{
			"pid":       "1000",
			"secretKey": epusdtTestSecret,
			"apiBase":   apiBase,
			"notifyUrl": "https://shop.example.test/callback",
			"returnUrl": "https://shop.example.test",
			"token":     "USDT",
			"network":   "bsc",
			"currency":  "CNY",
		})
		require.Error(t, err, "apiBase=%s should be rejected", apiBase)
	}
}

func TestEPUSDTRefusesRedirectAndRuntimePrivateTarget(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"t","status":2}}`))
	}))
	defer target.Close()

	redirector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()

	prov := newTestEPUSDT(t, redirector)
	require.NotNil(t, prov.httpClient.CheckRedirect)
	require.True(t, errors.Is(prov.httpClient.CheckRedirect(&http.Request{}, nil), http.ErrUseLastResponse))

	_, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{OrderID: "order-redir", Amount: "1.00"})
	require.Error(t, err)
	_, err = prov.QueryOrder(context.Background(), "trade-redir")
	require.Error(t, err)
	require.Zero(t, targetHits.Load(), "EPUSDT must never follow 3xx redirects")

	// With default production policy (AllowPrivate=false), runtime doJSON must
	// reject private targets even if config was mutated after construction.
	prov.outboundPolicy.AllowPrivate = false
	_, err = prov.QueryOrder(context.Background(), "trade-private")
	require.Error(t, err)
}

func expectedEPUSDTSignature(values map[string]any, secret string) string {
	parts := make([]string, 0, len(values))
	for key, value := range values {
		if key == "signature" || value == nil {
			continue
		}
		var formatted string
		switch v := value.(type) {
		case string:
			formatted = v
		case float64:
			formatted = strconv.FormatFloat(v, 'f', -1, 64)
		case int:
			formatted = strconv.Itoa(v)
		case bool:
			formatted = strconv.FormatBool(v)
		}
		if formatted != "" {
			parts = append(parts, key+"="+formatted)
		}
	}
	sort.Strings(parts)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(strings.Join(parts, "&")))
	return hex.EncodeToString(mac.Sum(nil))
}
