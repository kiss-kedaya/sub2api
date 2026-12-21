package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type upstreamChannelHandlerTestEncryptor struct{}

func (upstreamChannelHandlerTestEncryptor) Encrypt(plaintext string) (string, error) {
	return "ENC:" + plaintext, nil
}
func (upstreamChannelHandlerTestEncryptor) Decrypt(ciphertext string) (string, error) {
	return strings.TrimPrefix(ciphertext, "ENC:"), nil
}

type stubUpstreamChannelRepo struct {
	nextID   int64
	channels map[int64]*service.UpstreamChannel
}

func newStubUpstreamChannelRepo() *stubUpstreamChannelRepo {
	return &stubUpstreamChannelRepo{nextID: 1, channels: map[int64]*service.UpstreamChannel{}}
}

func (r *stubUpstreamChannelRepo) ListUpstreamChannels(_ context.Context, _ service.UpstreamChannelFilter) ([]service.UpstreamChannel, int64, error) {
	items := make([]service.UpstreamChannel, 0, len(r.channels))
	for _, ch := range r.channels {
		cp := *ch
		items = append(items, cp)
	}
	return items, int64(len(items)), nil
}

func (r *stubUpstreamChannelRepo) GetUpstreamChannel(_ context.Context, id int64) (*service.UpstreamChannel, error) {
	ch, ok := r.channels[id]
	if !ok {
		return nil, service.ErrUpstreamChannelNotFound
	}
	cp := *ch
	return &cp, nil
}

func (r *stubUpstreamChannelRepo) CreateUpstreamChannel(_ context.Context, ch *service.UpstreamChannel) error {
	cp := *ch
	cp.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	cp.CreatedAt, cp.UpdatedAt = now, now
	r.channels[cp.ID] = &cp
	ch.ID = cp.ID
	return nil
}

func (r *stubUpstreamChannelRepo) UpdateUpstreamChannel(_ context.Context, ch *service.UpstreamChannel) error {
	cp := *ch
	r.channels[ch.ID] = &cp
	return nil
}

func (r *stubUpstreamChannelRepo) UpdateUpstreamChannelSession(_ context.Context, update service.UpstreamChannelSessionUpdate) (bool, error) {
	ch, ok := r.channels[update.ChannelID]
	if !ok {
		return false, nil
	}
	if ch.SiteKind != update.ExpectedSiteKind || ch.SiteURL != update.ExpectedSiteURL ||
		ch.Username != update.ExpectedUsername || ch.Password != update.ExpectedPassword ||
		ch.AccessToken != update.ExpectedAccessToken {
		return false, nil
	}
	cp := *ch
	if update.UpdateTokens {
		cp.AccessToken = update.AccessToken
		cp.RefreshToken = update.RefreshToken
		cp.SessionExpiresAt = update.SessionExpiresAt
	}
	if update.UpdateAuthUserID {
		cp.AuthUserID = update.AuthUserID
	}
	if update.LastLoginAt != nil {
		cp.LastLoginAt = update.LastLoginAt
	}
	cp.LastLoginError = update.LastLoginError
	cp.SessionError = update.SessionError
	r.channels[update.ChannelID] = &cp
	return true, nil
}

func (r *stubUpstreamChannelRepo) RecordUpstreamChannelLoginFailure(_ context.Context, failure service.UpstreamChannelLoginFailure) error {
	ch, ok := r.channels[failure.ChannelID]
	if !ok {
		return nil
	}
	if ch.SiteKind == failure.ExpectedSiteKind &&
		ch.SiteURL == failure.ExpectedSiteURL &&
		ch.Username == failure.ExpectedUsername &&
		ch.Password == failure.ExpectedPassword &&
		ch.AccessToken == failure.ExpectedAccessToken &&
		(ch.LastLoginAt == nil || ch.LastLoginAt.Before(failure.RecordedAt)) {
		cp := *ch
		cp.LastLoginError = failure.LastLoginError
		r.channels[failure.ChannelID] = &cp
	}
	return nil
}

func (r *stubUpstreamChannelRepo) UpdateUpstreamChannelSyncState(_ context.Context, id int64, expectedSiteKind, expectedSiteURL string, lastSyncAt *time.Time, lastSyncError string) error {
	if ch, ok := r.channels[id]; ok && ch.SiteKind == expectedSiteKind && ch.SiteURL == expectedSiteURL {
		cp := *ch
		if lastSyncAt != nil {
			cp.LastSyncAt = lastSyncAt
		}
		cp.LastSyncError = lastSyncError
		r.channels[id] = &cp
	}
	return nil
}

func (r *stubUpstreamChannelRepo) DeleteUpstreamChannel(_ context.Context, id int64) error {
	delete(r.channels, id)
	return nil
}

func (r *stubUpstreamChannelRepo) ListUpstreamChannelsForSync(_ context.Context) ([]service.UpstreamChannel, error) {
	return nil, nil
}

func (r *stubUpstreamChannelRepo) UpsertUpstreamAnnouncements(_ context.Context, _ int64, _ []service.UpstreamAnnouncement) (int, int, []string, error) {
	return 0, 0, nil, nil
}

func (r *stubUpstreamChannelRepo) CountUpstreamAnnouncements(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func (r *stubUpstreamChannelRepo) ListUpstreamAnnouncements(_ context.Context, _ int64, _, _ int) ([]service.UpstreamAnnouncementRecord, int64, error) {
	return nil, 0, nil
}

func (r *stubUpstreamChannelRepo) MarkUpstreamAnnouncementsPushed(_ context.Context, _ int64) error {
	return nil
}

func (r *stubUpstreamChannelRepo) RecordNotificationDelivery(_ context.Context, _ service.NotificationDelivery) error {
	return nil
}

func (r *stubUpstreamChannelRepo) PruneNotificationDeliveries(_ context.Context, _ time.Time) error {
	return nil
}

func TestUpstreamChannelHandlerNewAPIEndpointsAndUnsupportedErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var selfHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 500000, "system_name": "DemoNew"}})
		case "/api/user/self":
			selfHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"id": 5, "quota": 1500000, "used_quota": 500000, "request_count": 10, "group": "pro"}})
		case "/api/token/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []map[string]any{{
					"id": 1, "name": "tok-1", "key": "rawPlainSecret99", "status": 1,
					"remain_quota": 500000, "used_quota": 0, "unlimited_quota": false, "group": "pro",
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)

	repo := newStubUpstreamChannelRepo()
	client := service.NewUpstreamChannelClient()
	client.SetPrivateTargetsAllowed(true)
	svc := service.NewUpstreamChannelServiceWithClient(repo, upstreamChannelHandlerTestEncryptor{}, client)
	h := NewUpstreamChannelHandler(svc)

	router := gin.New()
	g := router.Group("/api/v1/admin/upstream-monitor")
	g.POST("/channels", h.Create)
	g.GET("/channels/:id", h.Get)
	g.GET("/channels/:id/balance", h.Balance)
	g.GET("/channels/:id/api-keys", h.APIKeys)
	g.GET("/channels/:id/recharge", h.RechargeInfo)
	g.POST("/channels/:id/recharge", h.CreateRecharge)
	g.GET("/channels/:id/subscriptions", h.SubscriptionInfo)
	g.GET("/channels/:id/subscriptions/usage", h.SubscriptionUsage)
	g.POST("/channels/:id/subscriptions", h.CreateSubscription)

	// Invalid site_kind returns 400.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/channels",
		bytes.NewBufferString(`{"name":"bad","site_kind":"invalid","site_url":"https://a.example.com","username":"u","password":"p"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Valid New API channel creation never returns plaintext token in JSON response.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/channels",
		bytes.NewBufferString(`{"name":"NewAPI Site","site_kind":"newapi","site_url":"`+upstream.URL+`","auth_user_id":5,"access_token":"my-secret-token-xyz"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.NotContains(t, rec.Body.String(), "my-secret-token-xyz")
	require.Contains(t, rec.Body.String(), `"site_kind":"newapi"`)
	require.Contains(t, rec.Body.String(), `"has_access_token":true`)

	// Balance returns rich USD balance detail for New API.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/channels/1/balance", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"balance":3`)
	require.Contains(t, rec.Body.String(), `"used_balance":1`)
	require.Contains(t, rec.Body.String(), `"group":"pro"`)
	require.Contains(t, rec.Body.String(), `"unit":"USD"`)

	// APIKeys list strips plaintext key and preserves key_masked.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/channels/1/api-keys", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "rawPlainSecret99")
	require.Contains(t, rec.Body.String(), `"key_masked":"sk-rawP...et99"`)

	// Sub2API-only billing/subscription routes return 501 with UNSUPPORTED_FOR_SITE_KIND.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/admin/upstream-monitor/channels/1/recharge", ""},
		{http.MethodPost, "/api/v1/admin/upstream-monitor/channels/1/recharge", `{"amount":10,"payment_method":"alipay","confirm":true}`},
		{http.MethodGet, "/api/v1/admin/upstream-monitor/channels/1/subscriptions", ""},
		{http.MethodGet, "/api/v1/admin/upstream-monitor/channels/1/subscriptions/usage", ""},
		{http.MethodPost, "/api/v1/admin/upstream-monitor/channels/1/subscriptions", `{"plan_id":"1","payment_method":"alipay","confirm":true}`},
	} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusNotImplemented, rec.Code, tc.method+" "+tc.path)
		var resp struct {
			Code   int    `json:"code"`
			Reason string `json:"reason"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, "UNSUPPORTED_FOR_SITE_KIND", resp.Reason)
	}

	// Wiring outbound URL policy with AllowInsecureHTTP still refuses sending New API credentials over HTTP.
	svc.SetOutboundURLPolicy(&config.Config{
		Security: config.SecurityConfig{
			URLAllowlist: config.URLAllowlistConfig{
				AllowInsecureHTTP:                true,
				UpstreamChannelAllowPrivateHosts: true,
			},
		},
	})
	selfHits.Store(0)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/admin/upstream-monitor/channels/1/balance", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Zero(t, selfHits.Load(), "authenticated /api/user/self must never be called over plaintext HTTP")
	require.Contains(t, rec.Body.String(), "HTTPS")
}

type failingDecryptUpstreamEncryptor struct {
	err error
}

func (e failingDecryptUpstreamEncryptor) Encrypt(plaintext string) (string, error) {
	return "ENC:" + plaintext, nil
}
func (e failingDecryptUpstreamEncryptor) Decrypt(string) (string, error) {
	return "", e.err
}

func TestUpstreamChannelHandlerLoginSanitizesErrorsAndNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := newStubUpstreamChannelRepo()
	repo.channels[9] = &service.UpstreamChannel{
		ID: 9, Name: "broken", SiteKind: service.UpstreamChannelSiteKindSub2API,
		SiteURL: "https://relay.example.com", Username: "u", Password: "enc:upstream:v1:ENC:stored-ciphertext",
		Status: service.UpstreamChannelStatusActive,
	}
	svc := service.NewUpstreamChannelService(repo, failingDecryptUpstreamEncryptor{
		err: errors.New("decrypt failed: db-key=internal-secret-leak"),
	})
	h := NewUpstreamChannelHandler(svc)

	router := gin.New()
	router.POST("/api/v1/admin/upstream-monitor/channels/:id/login", h.Login)

	// Missing channel returns 404.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/channels/999/login", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)

	// Raw internal decrypt failure returns sanitized 502 without leaking secret text.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/upstream-monitor/channels/9/login", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.NotContains(t, rec.Body.String(), "internal-secret-leak")
	require.NotContains(t, rec.Body.String(), "decrypt failed")
	require.Contains(t, rec.Body.String(), "UPSTREAM_LOGIN_FAILED")
	require.Contains(t, rec.Body.String(), "upstream login failed")
}
