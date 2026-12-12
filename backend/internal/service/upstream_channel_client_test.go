package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// newLocalUpstreamChannelClient 用于单元测试：本文件的服务器都是 127.0.0.1
// 的 httptest，拨号期私网拦截默认会拒绝；生产路径的拦截由 urlvalidator 测试覆盖。
func newLocalUpstreamChannelClient() *UpstreamChannelClient {
	client := NewUpstreamChannelClient()
	client.SetPrivateTargetsAllowed(true)
	return client
}

func upstreamTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func TestUpstreamChannelClientLogin(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/auth/login", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		body, _ := io.ReadAll(r.Body)
		var payload map[string]string
		require.NoError(t, json.Unmarshal(body, &payload))
		require.Equal(t, "ops@example.com", payload["email"])
		require.Equal(t, "secret", payload["password"])
		writeJSON(w, http.StatusOK, map[string]any{
			"code": 0,
			"data": map[string]any{
				"access_token":  "access-1",
				"refresh_token": "refresh-1",
				"expires_in":    3600,
			},
		})
	})

	client := newLocalUpstreamChannelClient()
	session, err := client.Login(context.Background(), server.URL, "ops@example.com", "secret", "", "")
	require.NoError(t, err)
	require.Equal(t, "access-1", session.AccessToken)
	require.Equal(t, "refresh-1", session.RefreshToken)
	require.False(t, session.Expired(client.clock()))
}

func TestUpstreamChannelClientLoginRequires2FA(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"code": 0, "data": map[string]any{"requires_2fa": true}})
	})

	client := newLocalUpstreamChannelClient()
	_, err := client.Login(context.Background(), server.URL, "ops@example.com", "secret", "", "")
	require.ErrorIs(t, err, ErrUpstreamChannelRequires2FA)
}

func TestUpstreamChannelClientLoginErrorEnvelope(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"code": 1001, "message": "invalid credentials"})
	})

	client := newLocalUpstreamChannelClient()
	_, err := client.Login(context.Background(), server.URL, "ops@example.com", "wrong", "", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid credentials")
}

func TestUpstreamChannelClientHTTPErrorSurfacesMessage(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": 401, "message": "token expired"})
	})

	client := newLocalUpstreamChannelClient()
	_, err := client.Balance(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "x"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "401")
}

func TestUpstreamChannelClientBalanceFallsBackToProfile(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/me":
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "not found"})
		case "/api/v1/user/profile":
			writeJSON(w, http.StatusOK, map[string]any{"balance": 42.5})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client := newLocalUpstreamChannelClient()
	balance, err := client.Balance(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "x"})
	require.NoError(t, err)
	require.Equal(t, 42.5, balance)
}

func TestUpstreamChannelClientAnnouncements(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/announcements", r.URL.Path)
		require.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": 1, "title": "维护", "content": "今晚维护", "notify_mode": "popup", "starts_at": "2026-11-05T08:00:00Z"},
			{"id": 0, "title": "无 id", "content": "哈希身份", "created_at": "2026-11-04T08:00:00Z"},
		})
	})

	client := newLocalUpstreamChannelClient()
	items, err := client.Announcements(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "token"})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "1", items[0].SourceKey)
	require.True(t, strings.HasPrefix(items[1].SourceKey, "h:"))
	require.NotNil(t, items[0].PublishedAt)
}

func TestUpstreamChannelClientListAPIKeys(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/keys":
			require.Equal(t, "1", r.URL.Query().Get("page"))
			require.Equal(t, "inactive", r.URL.Query().Get("status"))
			writeJSON(w, http.StatusOK, map[string]any{
				"items": []map[string]any{{
					"id": 11, "name": "team", "status": "inactive", "group_id": 5,
					"quota": 100, "quota_used": 20, "ip_whitelist": []string{"10.0.0.1"},
				}},
				"total": 1, "page": 1, "page_size": 20, "pages": 1,
			})
		case "/api/v1/groups/available":
			writeJSON(w, http.StatusOK, []map[string]any{{"id": 5, "name": "vip", "rate_multiplier": 0.8}})
		case "/api/v1/groups/rates":
			writeJSON(w, http.StatusOK, map[string]float64{"5": 0.75})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client := newLocalUpstreamChannelClient()
	page, err := client.ListAPIKeys(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "token"}, UpstreamAPIKeyQuery{
		Page: 1, PageSize: 20, Status: "disabled",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), page.Total)
	require.Len(t, page.Items, 1)
	require.Equal(t, "disabled", page.Items[0].Status, "upstream inactive maps to our disabled")
	require.Equal(t, "vip", page.Items[0].GroupName)
	require.Equal(t, 0.75, page.Items[0].GroupRatio, "rate override wins")
}

func TestUpstreamChannelClientRechargeInfoAndOrder(t *testing.T) {
	var orderPayload map[string]any
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/payment/checkout-info":
			writeJSON(w, http.StatusOK, map[string]any{
				"global_min": 5, "global_max": 500,
				"help_text": "充值到上游账户",
				"methods": map[string]any{
					"alipay": map[string]any{"single_min": 10, "single_max": 400, "available": true},
				},
				"plans": []map[string]any{{
					"id": 7, "name": "月付", "description": "标准", "price": 99,
					"validity_days": 1, "validity_unit": "month", "group_name": "vip",
					"features": []string{"高并发"},
				}},
			})
		case "/api/v1/payment/orders":
			body, _ := io.ReadAll(r.Body)
			require.NoError(t, json.Unmarshal(body, &orderPayload))
			writeJSON(w, http.StatusOK, map[string]any{"pay_url": "https://pay.example.com/x", "expires_at": "2026-11-05T10:00:00Z"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client := newLocalUpstreamChannelClient()
	session := &UpstreamChannelSession{AccessToken: "token"}

	info, err := client.RechargeInfo(context.Background(), server.URL, "", session)
	require.NoError(t, err)
	require.Equal(t, 5.0, info.MinAmount)
	require.Len(t, info.Methods, 1)
	require.Equal(t, "alipay", info.Methods[0].Type)

	plans, err := client.SubscriptionInfo(context.Background(), server.URL, "", session)
	require.NoError(t, err)
	require.Len(t, plans.Plans, 1)
	require.Equal(t, "7", plans.Plans[0].ID)
	require.Equal(t, "1 个月", plans.Plans[0].Validity)

	launch, err := client.CreateRecharge(context.Background(), server.URL, "", session, UpstreamRechargeRequest{
		Amount: 12.345, PaymentMethod: "alipay",
	})
	require.NoError(t, err)
	require.Equal(t, "https://pay.example.com/x", launch.PayURL)
	require.Equal(t, "balance", orderPayload["order_type"])
	require.Equal(t, 12.35, orderPayload["amount"])

	_, err = client.CreateSubscription(context.Background(), server.URL, "", session, UpstreamSubscriptionRequest{
		PlanID: "7", PaymentMethod: "alipay",
	})
	require.NoError(t, err)
	require.Equal(t, "subscription", orderPayload["order_type"])
	require.Equal(t, float64(7), orderPayload["plan_id"])
}

func TestUpstreamChannelClientRejectsBadPaymentInput(t *testing.T) {
	client := newLocalUpstreamChannelClient()
	session := &UpstreamChannelSession{AccessToken: "token"}

	_, err := client.CreateRecharge(context.Background(), "https://example.com", "", session, UpstreamRechargeRequest{Amount: 0, PaymentMethod: "alipay"})
	require.Error(t, err)

	_, err = client.CreateRecharge(context.Background(), "https://example.com", "", session, UpstreamRechargeRequest{Amount: 10, PaymentMethod: "card"})
	require.Error(t, err)

	_, err = client.CreateSubscription(context.Background(), "https://example.com", "", session, UpstreamSubscriptionRequest{PlanID: "abc", PaymentMethod: "alipay"})
	require.Error(t, err)
}

func TestUpstreamChannelClientRedeem(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/redeem", r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		var payload map[string]string
		require.NoError(t, json.Unmarshal(body, &payload))
		require.Equal(t, "CODE-1", payload["code"])
		writeJSON(w, http.StatusOK, map[string]any{
			"message": "兑换成功", "value": 20, "new_balance": 120.5,
		})
	})

	client := newLocalUpstreamChannelClient()
	result, err := client.Redeem(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "token"}, " CODE-1 ")
	require.NoError(t, err)
	require.Equal(t, "兑换成功", result.Message)
	require.Equal(t, "balance", result.Type)
	require.NotNil(t, result.NewBalance)
	require.Equal(t, 120.5, *result.NewBalance)

	_, err = client.Redeem(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "token"}, "  ")
	require.Error(t, err)
}

func TestUpstreamChannelClientPublicSettings(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/settings/public", r.URL.Path)
		writeJSON(w, http.StatusOK, map[string]any{"turnstile_enabled": true, "turnstile_site_key": "site-key"})
	})

	client := newLocalUpstreamChannelClient()
	enabled, key, err := client.PublicSettings(context.Background(), server.URL, "")
	require.NoError(t, err)
	require.True(t, enabled)
	require.Equal(t, "site-key", key)
}

func TestUpstreamChannelClientRejectsUnsafePayURL(t *testing.T) {
	for _, badPayURL := range []string{
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"https://trusted.example@evil.example/pay",
		"file:///etc/passwd",
	} {
		t.Run(badPayURL, func(t *testing.T) {
			server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, http.StatusOK, map[string]any{"pay_url": badPayURL})
			})
			client := newLocalUpstreamChannelClient()
			_, err := client.CreateRecharge(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "token"}, UpstreamRechargeRequest{
				Amount: 10, PaymentMethod: "alipay",
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "unsafe payment url")
		})
	}

	t.Run("strips unsafe pay_url while preserving usable qr_code", func(t *testing.T) {
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"pay_url": "javascript:alert(1)",
				"qr_code": "weixin://wxpay/bizpayurl?pr=safe123",
			})
		})
		client := newLocalUpstreamChannelClient()
		launch, err := client.CreateRecharge(context.Background(), server.URL, "", &UpstreamChannelSession{AccessToken: "token"}, UpstreamRechargeRequest{
			Amount: 10, PaymentMethod: "wxpay",
		})
		require.NoError(t, err)
		require.Empty(t, launch.PayURL)
		require.Equal(t, "weixin://wxpay/bizpayurl?pr=safe123", launch.QRCode)
	})
}

func TestUpstreamChannelClientPoolsAndBoundsTransports(t *testing.T) {
	client := NewUpstreamChannelClient()

	hc1, err := client.httpClient("http://127.0.0.1:8080")
	require.NoError(t, err)
	hc2, err := client.httpClient("http://127.0.0.1:8080")
	require.NoError(t, err)
	require.Same(t, hc1.Transport, hc2.Transport, "identical (proxyURL, allowPrivate) must reuse Transport")

	client.SetPrivateTargetsAllowed(true)
	hc3, err := client.httpClient("http://127.0.0.1:8080")
	require.NoError(t, err)
	require.NotSame(t, hc1.Transport, hc3.Transport, "allowPrivateTargets change must use distinct Transport")

	for i := 0; i < upstreamChannelMaxCachedTransports+20; i++ {
		_, err := client.httpClient(fmt.Sprintf("http://127.0.0.1:%d", 10000+i))
		require.NoError(t, err)
	}
	client.transportMu.Lock()
	cached := len(client.transports)
	client.transportMu.Unlock()
	require.LessOrEqual(t, cached, upstreamChannelMaxCachedTransports)
}
