package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type memoryUpstreamChannelRepo struct {
	nextID        int64
	channels      map[int64]*UpstreamChannel
	announcements map[int64][]UpstreamAnnouncementRecord
}

func newMemoryUpstreamChannelRepo() *memoryUpstreamChannelRepo {
	return &memoryUpstreamChannelRepo{
		nextID:        1,
		channels:      make(map[int64]*UpstreamChannel),
		announcements: make(map[int64][]UpstreamAnnouncementRecord),
	}
}

func cloneChannel(c *UpstreamChannel) *UpstreamChannel {
	if c == nil {
		return nil
	}
	cp := *c
	if c.AuthUserID != nil {
		v := *c.AuthUserID
		cp.AuthUserID = &v
	}
	if c.SessionExpiresAt != nil {
		v := *c.SessionExpiresAt
		cp.SessionExpiresAt = &v
	}
	if c.LastLoginAt != nil {
		v := *c.LastLoginAt
		cp.LastLoginAt = &v
	}
	if c.LastSyncAt != nil {
		v := *c.LastSyncAt
		cp.LastSyncAt = &v
	}
	if c.Tags != nil {
		cp.Tags = append([]string(nil), c.Tags...)
	}
	return &cp
}

func (r *memoryUpstreamChannelRepo) ListUpstreamChannels(_ context.Context, filter UpstreamChannelFilter) ([]UpstreamChannel, int64, error) {
	out := make([]UpstreamChannel, 0, len(r.channels))
	for _, ch := range r.channels {
		if filter.Status != "" && ch.Status != filter.Status {
			continue
		}
		if filter.SiteKind != "" && ch.SiteKind != filter.SiteKind {
			continue
		}
		out = append(out, *cloneChannel(ch))
	}
	return out, int64(len(out)), nil
}

func (r *memoryUpstreamChannelRepo) GetUpstreamChannel(_ context.Context, id int64) (*UpstreamChannel, error) {
	ch, ok := r.channels[id]
	if !ok {
		return nil, ErrUpstreamChannelNotFound
	}
	return cloneChannel(ch), nil
}

func (r *memoryUpstreamChannelRepo) CreateUpstreamChannel(_ context.Context, channel *UpstreamChannel) error {
	cp := cloneChannel(channel)
	cp.ID = r.nextID
	r.nextID++
	now := time.Now().UTC()
	cp.CreatedAt = now
	cp.UpdatedAt = now
	r.channels[cp.ID] = cp
	channel.ID = cp.ID
	return nil
}

func (r *memoryUpstreamChannelRepo) UpdateUpstreamChannel(_ context.Context, channel *UpstreamChannel) error {
	if _, ok := r.channels[channel.ID]; !ok {
		return ErrUpstreamChannelNotFound
	}
	cp := cloneChannel(channel)
	cp.UpdatedAt = time.Now().UTC()
	r.channels[channel.ID] = cp
	return nil
}

func (r *memoryUpstreamChannelRepo) UpdateUpstreamChannelSession(_ context.Context, update UpstreamChannelSessionUpdate) (bool, error) {
	ch, ok := r.channels[update.ChannelID]
	if !ok {
		return false, nil
	}
	expectedKind := strings.TrimSpace(update.ExpectedSiteKind)
	if expectedKind == "" {
		expectedKind = UpstreamChannelSiteKindSub2API
	}
	chKind := strings.TrimSpace(ch.SiteKind)
	if chKind == "" {
		chKind = UpstreamChannelSiteKindSub2API
	}
	if chKind != expectedKind || ch.SiteURL != update.ExpectedSiteURL ||
		ch.Username != update.ExpectedUsername || ch.Password != update.ExpectedPassword ||
		ch.AccessToken != update.ExpectedAccessToken {
		return false, nil
	}
	cp := cloneChannel(ch)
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
	cp.UpdatedAt = time.Now().UTC()
	r.channels[update.ChannelID] = cp
	return true, nil
}

func (r *memoryUpstreamChannelRepo) RecordUpstreamChannelLoginFailure(_ context.Context, failure UpstreamChannelLoginFailure) error {
	ch, ok := r.channels[failure.ChannelID]
	if !ok {
		return nil
	}
	if ch.SiteKind != failure.ExpectedSiteKind ||
		ch.SiteURL != failure.ExpectedSiteURL ||
		ch.Username != failure.ExpectedUsername ||
		ch.Password != failure.ExpectedPassword ||
		ch.AccessToken != failure.ExpectedAccessToken {
		return nil
	}
	if ch.LastLoginAt != nil && !ch.LastLoginAt.Before(failure.RecordedAt) {
		return nil
	}
	cp := cloneChannel(ch)
	cp.LastLoginError = failure.LastLoginError
	cp.UpdatedAt = time.Now().UTC()
	r.channels[failure.ChannelID] = cp
	return nil
}

func (r *memoryUpstreamChannelRepo) UpdateUpstreamChannelSyncState(_ context.Context, id int64, expectedSiteKind, expectedSiteURL string, lastSyncAt *time.Time, lastSyncError string) error {
	ch, ok := r.channels[id]
	if !ok {
		return nil
	}
	if ch.SiteKind != expectedSiteKind || ch.SiteURL != expectedSiteURL {
		return nil
	}
	cp := cloneChannel(ch)
	if lastSyncAt != nil {
		cp.LastSyncAt = lastSyncAt
	}
	cp.LastSyncError = lastSyncError
	cp.UpdatedAt = time.Now().UTC()
	r.channels[id] = cp
	return nil
}

func (r *memoryUpstreamChannelRepo) DeleteUpstreamChannel(_ context.Context, id int64) error {
	delete(r.channels, id)
	delete(r.announcements, id)
	return nil
}

func (r *memoryUpstreamChannelRepo) ListUpstreamChannelsForSync(_ context.Context) ([]UpstreamChannel, error) {
	out := make([]UpstreamChannel, 0, len(r.channels))
	for _, ch := range r.channels {
		if ch.Status == UpstreamChannelStatusActive && ch.SyncAnnouncements {
			out = append(out, *cloneChannel(ch))
		}
	}
	return out, nil
}

func (r *memoryUpstreamChannelRepo) UpsertUpstreamAnnouncements(_ context.Context, channelID int64, items []UpstreamAnnouncement) (int, int, []string, error) {
	existing := r.announcements[channelID]
	byKey := make(map[string]int, len(existing))
	for i, rec := range existing {
		byKey[rec.SourceKey] = i
	}
	added, updated := 0, 0
	var addedKeys []string
	for _, item := range items {
		if idx, ok := byKey[item.SourceKey]; ok {
			existing[idx].Title = item.Title
			existing[idx].Content = item.Content
			updated++
		} else {
			existing = append(existing, UpstreamAnnouncementRecord{
				ID:          int64(len(existing) + 1),
				ChannelID:   channelID,
				SourceKey:   item.SourceKey,
				Title:       item.Title,
				Content:     item.Content,
				NotifyMode:  item.NotifyMode,
				PublishedAt: item.PublishedAt,
				FirstSeenAt: time.Now().UTC(),
			})
			byKey[item.SourceKey] = len(existing) - 1
			added++
			addedKeys = append(addedKeys, item.SourceKey)
		}
	}
	r.announcements[channelID] = existing
	return added, updated, addedKeys, nil
}

func (r *memoryUpstreamChannelRepo) CountUpstreamAnnouncements(_ context.Context, channelID int64) (int64, error) {
	return int64(len(r.announcements[channelID])), nil
}

func (r *memoryUpstreamChannelRepo) ListUpstreamAnnouncements(_ context.Context, channelID int64, _, _ int) ([]UpstreamAnnouncementRecord, int64, error) {
	items := r.announcements[channelID]
	return items, int64(len(items)), nil
}

func (r *memoryUpstreamChannelRepo) MarkUpstreamAnnouncementsPushed(_ context.Context, channelID int64) error {
	now := time.Now().UTC()
	for i := range r.announcements[channelID] {
		r.announcements[channelID][i].PushedAt = &now
	}
	return nil
}

func (r *memoryUpstreamChannelRepo) RecordNotificationDelivery(_ context.Context, _ NotificationDelivery) error {
	return nil
}

func (r *memoryUpstreamChannelRepo) PruneNotificationDeliveries(_ context.Context, _ time.Time) error {
	return nil
}

func newTestUpstreamChannelService(t *testing.T) (*UpstreamChannelService, *memoryUpstreamChannelRepo) {
	t.Helper()
	repo := newMemoryUpstreamChannelRepo()
	svc := NewUpstreamChannelService(repo, outboundTestEncryptor{})
	svc.client.SetPrivateTargetsAllowed(true)
	return svc, repo
}

func TestUpstreamChannelServiceNewAPITokenModeEndToEnd(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"system_name": "Star NewAPI", "quota_per_unit": 500000, "display_in_currency": true},
			})
		case "/api/notice":
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": "Welcome to Star NewAPI"})
		case "/api/user/self":
			require.Equal(t, "Bearer test-sys-token-01", r.Header.Get("Authorization"))
			require.Equal(t, "88", r.Header.Get("New-Api-User"))
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"id": 88, "username": "star_ops", "group": "vip",
					"quota": 2000000, "used_quota": 500000, "request_count": 33,
				},
			})
		case "/api/user/self/groups":
			writeJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "not found"})
		case "/api/token/":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": []map[string]any{{
					"id": 5, "name": "k1", "key": "rawTok12345678", "status": 1,
					"remain_quota": 500000, "used_quota": 0, "unlimited_quota": false, "group": "vip",
				}},
			})
		case "/api/user/topup":
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "ok", "data": 1000000})
		default:
			t.Fatalf("unexpected upstream request path: %s %s", r.Method, r.URL.Path)
		}
	})

	svc, _ := newTestUpstreamChannelService(t)
	uid := int64(88)
	created, err := svc.Create(context.Background(), UpstreamChannelInput{
		Name:        "Star Site",
		SiteKind:    UpstreamChannelSiteKindNewAPI,
		SiteURL:     server.URL,
		AuthUserID:  &uid,
		AccessToken: "test-sys-token-01",
	})
	require.NoError(t, err)
	require.Equal(t, UpstreamChannelSiteKindNewAPI, created.SiteKind)
	require.Equal(t, "uid:88", created.Username)
	require.True(t, created.HasAccessToken)
	require.True(t, created.HasSession)
	require.False(t, created.HasPassword)

	// JSON serialization must never leak plaintext secrets.
	encoded, err := json.Marshal(created)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "test-sys-token-01")

	// Login verifies System Access Token via /api/user/self.
	signedIn, err := svc.Login(context.Background(), created.ID)
	require.NoError(t, err)
	require.NotNil(t, signedIn.LastLoginAt)
	require.True(t, signedIn.HasAccessToken)

	// BalanceDetail returns rich USD metrics.
	bal, err := svc.BalanceDetail(context.Background(), created.ID)
	require.NoError(t, err)
	require.Equal(t, 4.0, bal.Balance)
	require.NotNil(t, bal.UsedBalance)
	require.Equal(t, 1.0, *bal.UsedBalance)
	require.Equal(t, "vip", bal.Group)
	require.Equal(t, "USD", bal.Unit)

	// SyncAnnouncements fetches /api/notice.
	syncRes, err := svc.SyncAnnouncements(context.Background(), created.ID)
	require.NoError(t, err)
	require.Equal(t, 1, syncRes.Fetched)
	require.Equal(t, 1, syncRes.Added)

	// APIKeyGroups degrades cleanly on 404.
	groups, err := svc.APIKeyGroups(context.Background(), created.ID)
	require.NoError(t, err)
	require.Empty(t, groups)

	// APIKeys works.
	keys, err := svc.APIKeys(context.Background(), created.ID, UpstreamAPIKeyQuery{})
	require.NoError(t, err)
	require.Len(t, keys.Items, 1)

	// Redeem works.
	redeem, err := svc.Redeem(context.Background(), created.ID, "CODE-NEWAPI", true)
	require.NoError(t, err)
	require.Equal(t, 2.0, redeem.Value)

	// Unsupported Sub2API operations return 501 UNSUPPORTED_FOR_SITE_KIND without hitting upstream.
	for name, callErr := range map[string]error{
		"RechargeInfo": func() error { _, e := svc.RechargeInfo(context.Background(), created.ID); return e }(),
		"CreateRecharge": func() error {
			_, e := svc.CreateRecharge(context.Background(), created.ID, UpstreamRechargeRequest{Amount: 10, PaymentMethod: "alipay"}, true)
			return e
		}(),
		"SubscriptionInfo":  func() error { _, e := svc.SubscriptionInfo(context.Background(), created.ID); return e }(),
		"SubscriptionUsage": func() error { _, e := svc.SubscriptionUsage(context.Background(), created.ID); return e }(),
		"CreateSubscription": func() error {
			_, e := svc.CreateSubscription(context.Background(), created.ID, UpstreamSubscriptionRequest{PlanID: "1", PaymentMethod: "alipay"}, true)
			return e
		}(),
	} {
		require.Error(t, callErr, name)
		require.True(t, errors.Is(callErr, ErrUpstreamChannelUnsupportedForSiteKind), name)
		require.Equal(t, http.StatusNotImplemented, infraerrors.Code(callErr), name)
		require.Equal(t, "UNSUPPORTED_FOR_SITE_KIND", infraerrors.Reason(callErr), name)
	}
}

func TestUpstreamChannelServiceNewAPICookieReloginOn401(t *testing.T) {
	var loginCount atomic.Int32
	var selfCount atomic.Int32

	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/login":
			n := loginCount.Add(1)
			http.SetCookie(w, &http.Cookie{
				Name:   "session",
				Value:  "sess-" + string(rune('0'+n)),
				MaxAge: 3600,
			})
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 99, "username": "bob"}})
		case "/api/user/self":
			c := selfCount.Add(1)
			if c == 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "message": "expired cookie"})
				return
			}
			require.Equal(t, "session=sess-2", r.Header.Get("Cookie"))
			require.Equal(t, "99", r.Header.Get("New-Api-User"))
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 99, "quota": 500000}})
		case "/api/status":
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 500000}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	svc, _ := newTestUpstreamChannelService(t)
	created, err := svc.Create(context.Background(), UpstreamChannelInput{
		Name:     "Cookie NewAPI",
		SiteKind: UpstreamChannelSiteKindNewAPI,
		SiteURL:  server.URL,
		Username: "bob",
		Password: "bob-password-1",
	})
	require.NoError(t, err)
	require.False(t, created.HasAccessToken)
	require.True(t, created.HasPassword)

	// First login populates cookie + AuthUserID=99.
	signedIn, err := svc.Login(context.Background(), created.ID)
	require.NoError(t, err)
	require.NotNil(t, signedIn.AuthUserID)
	require.Equal(t, int64(99), *signedIn.AuthUserID)

	// Balance hits 401 once, transparently re-logins, and succeeds on retry.
	bal, err := svc.Balance(context.Background(), created.ID)
	require.NoError(t, err)
	require.Equal(t, 1.0, bal)
	require.EqualValues(t, 2, loginCount.Load())
}

func TestUpstreamChannelServiceOriginChangeNeverReusesSecrets(t *testing.T) {
	svc, repo := newTestUpstreamChannelService(t)
	uid := int64(12)

	// New API channel: changing origin without new access_token/password is rejected and stored secret stays intact on original row.
	newAPICh, err := svc.Create(context.Background(), UpstreamChannelInput{
		Name:        "Origin NewAPI",
		SiteKind:    UpstreamChannelSiteKindNewAPI,
		SiteURL:     "https://a.example.com",
		AuthUserID:  &uid,
		AccessToken: "origin-a-token",
	})
	require.NoError(t, err)

	_, err = svc.Update(context.Background(), newAPICh.ID, UpstreamChannelInput{
		SiteURL: "https://b.example.com",
	})
	require.ErrorContains(t, err, "changing site url origin requires supplying a new access token or password")

	// Same origin (path change) keeps stored secret.
	sameOriginUpdated, err := svc.Update(context.Background(), newAPICh.ID, UpstreamChannelInput{
		SiteURL: "https://a.example.com/subpath/",
		Notes:   "same origin path edit",
	})
	require.NoError(t, err)
	require.True(t, sameOriginUpdated.HasAccessToken)

	// Origin change WITH new token succeeds and replaces old encrypted token.
	originReplaced, err := svc.Update(context.Background(), newAPICh.ID, UpstreamChannelInput{
		SiteURL:     "https://b.example.com",
		AuthUserID:  &uid,
		AccessToken: "origin-b-token",
	})
	require.NoError(t, err)
	stored := repo.channels[originReplaced.ID]
	plain, decErr := svc.decrypt(stored.AccessToken)
	require.NoError(t, decErr)
	require.Equal(t, newAPITokenSecretPrefix+"origin-b-token", plain)

	// Sub2API channel: changing origin without new password is also rejected.
	subCh, err := svc.Create(context.Background(), UpstreamChannelInput{
		Name:            "Origin Sub2API",
		SiteKind:        UpstreamChannelSiteKindSub2API,
		SiteURL:         "https://sub-a.example.com",
		Username:        "ops@example.com",
		Password:        "sub-a-pass",
		CaptchaEndpoint: "https://cap-a.example.com",
		CaptchaAPIKey:   "cap-a-secret",
	})
	require.NoError(t, err)

	_, err = svc.Update(context.Background(), subCh.ID, UpstreamChannelInput{
		SiteURL: "https://sub-b.example.com",
	})
	require.ErrorContains(t, err, "changing site url origin requires supplying a new password")

	// Changing captcha endpoint origin without new captcha key wipes old captcha key.
	capUpdated, err := svc.Update(context.Background(), subCh.ID, UpstreamChannelInput{
		CaptchaEndpoint: "https://cap-b.example.com",
	})
	require.NoError(t, err)
	require.False(t, capUpdated.HasCaptchaKey)
	require.Empty(t, repo.channels[subCh.ID].CaptchaAPIKey)
}

func TestUpstreamChannelAuditBodyRedactsSecrets(t *testing.T) {
	rawPayload := `{"name":"prod","site_kind":"newapi","site_url":"https://newapi.example.com","auth_user_id":12,"access_token":"secret-newapi-token-999","password":"secret-login-pass-999","captcha_api_key":"secret-captcha-key-999"}`
	redacted := RedactAuditBody([]byte(rawPayload), "application/json")
	require.NotContains(t, redacted, "secret-newapi-token-999")
	require.NotContains(t, redacted, "secret-login-pass-999")
	require.NotContains(t, redacted, "secret-captcha-key-999")
	require.True(t, strings.Contains(redacted, `"site_kind":"newapi"`))
	require.True(t, strings.Contains(redacted, `"access_token":"***"`))
	require.True(t, strings.Contains(redacted, `"password":"***"`))
	require.True(t, strings.Contains(redacted, `"captcha_api_key":"***"`))
}

func TestUpstreamChannelServiceCredentialAndConcurrencyGuards(t *testing.T) {
	t.Run("site kind switch clears password, credential edit clears cookie, and captcha default override clears key", func(t *testing.T) {
		svc, repo := newTestUpstreamChannelService(t)
		sub, err := svc.Create(context.Background(), UpstreamChannelInput{
			Name:            "Guard Sub",
			SiteKind:        UpstreamChannelSiteKindSub2API,
			SiteURL:         "https://sub.example.com",
			Username:        "alice",
			Password:        "sub-pw-1",
			CaptchaProvider: UpstreamCaptchaProviderCapSolver,
			CaptchaAPIKey:   "capsolver-default-secret",
		})
		require.NoError(t, err)

		// Switching site_kind sub2api -> newapi without new password/token must NOT retain Sub2API password.
		_, err = svc.Update(context.Background(), sub.ID, UpstreamChannelInput{
			SiteKind: UpstreamChannelSiteKindNewAPI,
		})
		require.ErrorContains(t, err, "New API channel requires")

		// Overriding blank default captcha endpoint with a custom origin without new key must clear stored key.
		updatedCap, err := svc.Update(context.Background(), sub.ID, UpstreamChannelInput{
			CaptchaEndpoint: "https://custom-solver.example.com",
		})
		require.NoError(t, err)
		require.False(t, updatedCap.HasCaptchaKey)
		require.Empty(t, repo.channels[sub.ID].CaptchaAPIKey)

		// Password/username change on cookie-backed New API channel discards previous cookie and AuthUserID.
		newCh, err := svc.Create(context.Background(), UpstreamChannelInput{
			Name:     "Cookie Switch",
			SiteKind: UpstreamChannelSiteKindNewAPI,
			SiteURL:  "https://new.example.com",
			Username: "alice",
			Password: "alice-pw",
		})
		require.NoError(t, err)
		encCookie, err := svc.encrypt(newAPICookieSecretPrefix + "session=alice-cookie")
		require.NoError(t, err)
		aliceUID := int64(42)
		exp := time.Now().UTC().Add(time.Hour)
		repo.channels[newCh.ID].AccessToken = encCookie
		repo.channels[newCh.ID].AuthUserID = &aliceUID
		repo.channels[newCh.ID].SessionExpiresAt = &exp

		updatedCreds, err := svc.Update(context.Background(), newCh.ID, UpstreamChannelInput{
			Username: "bob",
			Password: "bob-pw",
		})
		require.NoError(t, err)
		require.False(t, updatedCreds.HasSession)
		require.Nil(t, updatedCreds.AuthUserID)
		require.Empty(t, repo.channels[newCh.ID].AccessToken)
	})

	t.Run("late login cannot overwrite concurrent origin change", func(t *testing.T) {
		svc, repo := newTestUpstreamChannelService(t)
		var channelID int64
		serverA := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/user/login" {
				// Simulate admin changing channel origin A -> B while login to A is in-flight.
				uidB := int64(200)
				_, updateErr := svc.Update(context.Background(), channelID, UpstreamChannelInput{
					SiteURL:     "https://origin-b.example.com",
					AuthUserID:  &uidB,
					AccessToken: "origin-b-token",
				})
				require.NoError(t, updateErr)
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "stale-a-cookie", MaxAge: 3600})
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 100}})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		})

		ch, err := svc.Create(context.Background(), UpstreamChannelInput{
			Name:     "Race NewAPI",
			SiteKind: UpstreamChannelSiteKindNewAPI,
			SiteURL:  serverA.URL,
			Username: "alice",
			Password: "pw",
		})
		require.NoError(t, err)
		channelID = ch.ID

		_, err = svc.Login(context.Background(), channelID)
		require.ErrorContains(t, err, "channel settings changed during login")
		require.Equal(t, "https://origin-b.example.com", repo.channels[channelID].SiteURL)
		plain, decErr := svc.decrypt(repo.channels[channelID].AccessToken)
		require.NoError(t, decErr)
		require.Equal(t, newAPITokenSecretPrefix+"origin-b-token", plain)
	})
}

func TestUpstreamChannelServiceClearFlagsAndAnnouncementSyncFixes(t *testing.T) {
	t.Run("update supports clear_proxy_url clear_notes and clear_captcha_api_key", func(t *testing.T) {
		svc, repo := newTestUpstreamChannelService(t)
		ch, err := svc.Create(context.Background(), UpstreamChannelInput{
			Name:            "ClearTest",
			SiteKind:        UpstreamChannelSiteKindSub2API,
			SiteURL:         "https://up.example.com",
			Username:        "alice",
			Password:        "pw",
			ProxyURL:        "http://93.184.216.34:8080",
			Notes:           "old note",
			CaptchaProvider: "2captcha",
			CaptchaAPIKey:   "cap-secret",
		})
		require.NoError(t, err)
		require.Equal(t, "http://93.184.216.34:8080", ch.ProxyURL)
		require.Equal(t, "old note", ch.Notes)
		require.True(t, ch.HasCaptchaKey)

		updated, err := svc.Update(context.Background(), ch.ID, UpstreamChannelInput{
			ClearProxyURL:      true,
			ClearNotes:         true,
			ClearCaptchaAPIKey: true,
		})
		require.NoError(t, err)
		require.Empty(t, updated.ProxyURL)
		require.Empty(t, updated.Notes)
		require.False(t, updated.HasCaptchaKey)
		require.Empty(t, repo.channels[ch.ID].CaptchaAPIKey)
	})

	t.Run("NewAPI SyncAnnouncements returns session error instead of swallowing it", func(t *testing.T) {
		svc, repo := newTestUpstreamChannelService(t)
		ch, err := svc.Create(context.Background(), UpstreamChannelInput{
			Name:     "BadSession",
			SiteKind: UpstreamChannelSiteKindNewAPI,
			SiteURL:  "https://newapi.example.com",
			Username: "alice",
			Password: "pw",
		})
		require.NoError(t, err)
		// Corrupt encrypted password so session() fails deterministically and records LastSyncError.
		repo.channels[ch.ID].Password = upstreamChannelCipherPrefix + "corrupted-ciphertext"
		_, err = svc.SyncAnnouncements(context.Background(), ch.ID)
		require.Error(t, err)
		require.NotEmpty(t, repo.channels[ch.ID].LastSyncError)
		require.Nil(t, repo.channels[ch.ID].LastSyncAt)
	})

	t.Run("non-first SyncAnnouncements pushes only added items and marks pushed_at", func(t *testing.T) {
		now := time.Now().UTC()
		first := true
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/auth/login":
				writeJSON(w, http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{"access_token": "tok", "refresh_token": "ref", "expires_in": 3600},
				})
			case "/api/v1/announcements":
				items := []map[string]any{
					{"id": 1, "title": "old", "content": "old body", "published_at": now.Format(time.RFC3339)},
				}
				if !first {
					items = append(items, map[string]any{
						"id": 2, "title": "brand-new", "content": "new body", "published_at": now.Format(time.RFC3339),
					})
				}
				writeJSON(w, http.StatusOK, map[string]any{"code": 0, "data": items})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		svc, repo := newTestUpstreamChannelService(t)
		var titles []string
		hub := NewNotificationHub()
		hub.Register(NotificationChannelFunc{ChannelName: "test", Send: func(_ context.Context, msg NotificationMessage) error {
			titles = append(titles, msg.Title)
			return nil
		}})
		svc.SetNotificationHub(hub)

		ch, err := svc.Create(context.Background(), UpstreamChannelInput{
			Name: "SubSite", SiteKind: UpstreamChannelSiteKindSub2API, SiteURL: server.URL, Username: "u", Password: "p",
		})
		require.NoError(t, err)

		res1, err := svc.SyncAnnouncements(context.Background(), ch.ID)
		require.NoError(t, err)
		require.Equal(t, 1, res1.Seeded)
		require.Empty(t, titles)

		first = false
		res2, err := svc.SyncAnnouncements(context.Background(), ch.ID)
		require.NoError(t, err)
		require.Equal(t, 1, res2.Added)
		require.Equal(t, 1, res2.Pushed)
		require.Len(t, titles, 1)
		require.Contains(t, titles[0], "brand-new")
		for _, rec := range repo.announcements[ch.ID] {
			require.NotNil(t, rec.PushedAt, "pushed_at must be stamped after successful push")
		}
	})
}
