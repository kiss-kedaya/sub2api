package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUpstreamChannelClientNewAPIStatusAndAnnouncements(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/status":
			require.Empty(t, r.Header.Get("Authorization"), "public /api/status must not carry auth header")
			require.Empty(t, r.Header.Get("New-Api-User"), "public /api/status must not carry user header")
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"system_name":         "Acme NewAPI",
					"quota_per_unit":      250000,
					"display_in_currency": true,
					"turnstile_check":     true,
					"turnstile_site_key":  "ts-site-key",
					"announcements": []map[string]any{
						{
							"content":     "Model pricing updated\nDetails inside",
							"publishDate": "2026-11-28T08:00:00Z",
							"type":        "info",
						},
					},
				},
			})
		case "/api/notice":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    "Scheduled maintenance at 02:00 UTC",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client := newLocalUpstreamChannelClient()
	status, err := client.NewAPIStatus(context.Background(), server.URL, "")
	require.NoError(t, err)
	require.Equal(t, "Acme NewAPI", status.SystemName)
	require.Equal(t, 250000.0, status.QuotaPerUnit)
	require.True(t, status.DisplayInCurrency)
	require.True(t, status.TurnstileEnabled)
	require.Equal(t, "ts-site-key", status.TurnstileSiteKey)

	items, err := client.NewAPIAnnouncements(context.Background(), server.URL, "", nil)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, "Model pricing updated", items[0].Title)
	require.Equal(t, "info", items[0].NotifyMode)
	require.NotNil(t, items[0].PublishedAt)
	require.Equal(t, "Acme NewAPI 公告", items[1].Title)
	require.Equal(t, "Scheduled maintenance at 02:00 UTC", items[1].Content)
}

func TestUpstreamChannelClientNewAPILoginAndSelf(t *testing.T) {
	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/user/login":
			require.Equal(t, http.MethodPost, r.Method)
			require.Equal(t, "turn-tok", r.URL.Query().Get("turnstile"))
			var payload map[string]string
			body, _ := io.ReadAll(r.Body)
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, "alice", payload["username"])
			require.Equal(t, "pw-test-1", payload["password"])
			http.SetCookie(w, &http.Cookie{
				Name:   "session",
				Value:  "sess-cookie-val",
				MaxAge: 7200,
				Path:   "/",
			})
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"id": 42, "username": "alice"},
			})
		case "/api/user/self":
			require.Equal(t, "42", r.Header.Get("New-Api-User"))
			if r.Header.Get("Cookie") != "" {
				require.Equal(t, "session=sess-cookie-val", r.Header.Get("Cookie"))
				require.Empty(t, r.Header.Get("Authorization"))
			} else {
				require.Equal(t, "Bearer sys-token-val", r.Header.Get("Authorization"))
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"id":            42,
					"username":      "alice",
					"display_name":  "Alice",
					"group":         "vip",
					"quota":         1250000,
					"used_quota":    250000,
					"request_count": 19,
				},
			})
		case "/api/status":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"system_name": "Demo", "quota_per_unit": 500000, "display_in_currency": true},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client := newLocalUpstreamChannelClient()
	sess, err := client.NewAPILogin(context.Background(), server.URL, "alice", "pw-test-1", "turn-tok", "")
	require.NoError(t, err)
	require.Equal(t, newAPIAuthKindCookie, sess.AuthKind)
	require.Equal(t, "session=sess-cookie-val", sess.AccessToken)
	require.Equal(t, int64(42), sess.UserID)
	require.False(t, sess.Expired(client.clock()))

	profile, err := client.NewAPISelf(context.Background(), server.URL, "", sess)
	require.NoError(t, err)
	require.Equal(t, 2.5, profile.BalanceUSD)
	require.Equal(t, 0.5, profile.UsedUSD)
	require.Equal(t, int64(19), profile.RequestCount)
	require.Equal(t, "vip", profile.Group)

	// Also verify System Access Token mode.
	tokenSess := &UpstreamChannelSession{AccessToken: "sys-token-val", UserID: 42, AuthKind: newAPIAuthKindToken}
	profile2, err := client.NewAPISelf(context.Background(), server.URL, "", tokenSess)
	require.NoError(t, err)
	require.Equal(t, 2.5, profile2.BalanceUSD)
}

func TestUpstreamChannelClientNewAPILoginErrors(t *testing.T) {
	t.Run("requires 2FA", func(t *testing.T) {
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": "2FA code required"})
		})
		client := newLocalUpstreamChannelClient()
		_, err := client.NewAPILogin(context.Background(), server.URL, "alice", "pw", "", "")
		require.ErrorIs(t, err, ErrUpstreamChannelRequires2FA)
	})

	t.Run("missing session cookie", func(t *testing.T) {
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 7}})
		})
		client := newLocalUpstreamChannelClient()
		_, err := client.NewAPILogin(context.Background(), server.URL, "alice", "pw", "", "")
		require.ErrorContains(t, err, "session cookie")
	})
}

func TestUpstreamChannelClientNewAPIGroupsDegradesGracefullyOn404(t *testing.T) {
	t.Run("404 returns empty list", func(t *testing.T) {
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "/api/user/self/groups", r.URL.Path)
			writeJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "not found"})
		})
		client := newLocalUpstreamChannelClient()
		groups, err := client.NewAPIAPIKeyGroups(context.Background(), server.URL, "", &UpstreamChannelSession{
			AccessToken: "tok", UserID: 9, AuthKind: newAPIAuthKindToken,
		})
		require.NoError(t, err)
		require.Empty(t, groups)
	})

	t.Run("map object groups parsed and sorted", func(t *testing.T) {
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"vip":     map[string]any{"desc": "VIP tier", "ratio": 0.8},
					"default": map[string]any{"desc": "Default tier", "ratio": 1.0},
				},
			})
		})
		client := newLocalUpstreamChannelClient()
		groups, err := client.NewAPIAPIKeyGroups(context.Background(), server.URL, "", &UpstreamChannelSession{
			AccessToken: "tok", UserID: 9, AuthKind: newAPIAuthKindToken,
		})
		require.NoError(t, err)
		require.Len(t, groups, 2)
		require.Equal(t, "default", groups[0].Name)
		require.Equal(t, "vip", groups[1].Name)
		require.Equal(t, 0.8, groups[1].Ratio)
	})
}

func TestUpstreamChannelClientNewAPITokensCRUDRevealAndRedeem(t *testing.T) {
	var createdPayload map[string]any
	var statusOnlyCalled atomic.Bool
	var fullUpdatePayload map[string]any
	var deletedID atomic.Int64

	server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status" {
			require.Empty(t, r.Header.Get("Authorization"))
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"quota_per_unit": 500000, "display_in_currency": true},
			})
			return
		}
		require.Equal(t, "Bearer sys-tok-1", r.Header.Get("Authorization"))
		require.Equal(t, "77", r.Header.Get("New-Api-User"))

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/token/":
			require.Equal(t, "0", r.URL.Query().Get("p"))
			require.Contains(t, []string{"20", "100"}, r.URL.Query().Get("size"))
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"total": 2,
					"items": []map[string]any{
						{
							"id": 10, "name": "prod-main", "key": "abcd1234efgh5678", "status": 1,
							"remain_quota": 1500000, "used_quota": 500000, "unlimited_quota": false,
							"expired_time": int64(1800000000), "group": "vip", "allow_ips": "1.1.1.1\n2.2.2.2",
						},
						{
							"id": 11, "name": "backup-key", "key": "xyz98765432100", "status": 2,
							"remain_quota": 0, "used_quota": 100000, "unlimited_quota": true,
							"expired_time": int64(-1), "group": "default",
						},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/token/":
			body, _ := io.ReadAll(r.Body)
			require.NoError(t, json.Unmarshal(body, &createdPayload))
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": ""})
		case r.Method == http.MethodGet && r.URL.Path == "/api/token/10":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"id": 10, "name": "prod-main", "key": "abcd***5678", "status": 1,
					"remain_quota": 1500000, "used_quota": 500000, "unlimited_quota": false,
					"expired_time": int64(-1), "model_limits_enabled": true, "model_limits": "gpt-4o",
					"group": "vip",
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/token/10/key":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"key": "demoRawKey9988"},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/token/":
			body, _ := io.ReadAll(r.Body)
			if r.URL.Query().Get("status_only") == "true" {
				statusOnlyCalled.Store(true)
				var p map[string]any
				require.NoError(t, json.Unmarshal(body, &p))
				require.Equal(t, float64(10), p["id"])
				require.Equal(t, float64(2), p["status"])
				writeJSON(w, http.StatusOK, map[string]any{"success": true})
				return
			}
			require.NoError(t, json.Unmarshal(body, &fullUpdatePayload))
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/token/11":
			deletedID.Store(11)
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
		case r.Method == http.MethodPost && r.URL.Path == "/api/user/topup":
			var p map[string]string
			body, _ := io.ReadAll(r.Body)
			require.NoError(t, json.Unmarshal(body, &p))
			require.Equal(t, "TOPUP-CODE-1", p["key"])
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "兑换成功", "data": 2500000})
		case r.Method == http.MethodGet && r.URL.Path == "/api/user/self":
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data":    map[string]any{"id": 77, "quota": 5000000, "used_quota": 0},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	client := newLocalUpstreamChannelClient()
	client.now = func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }
	sess := &UpstreamChannelSession{AccessToken: "sys-tok-1", UserID: 77, AuthKind: newAPIAuthKindToken}

	page, err := client.NewAPIListAPIKeys(context.Background(), server.URL, "", sess, UpstreamAPIKeyQuery{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, int64(2), page.Total)
	require.Len(t, page.Items, 2)
	require.Equal(t, "active", page.Items[0].Status)
	require.Equal(t, 4.0, page.Items[0].Quota)
	require.Equal(t, 1.0, page.Items[0].QuotaUsed)
	require.NotNil(t, page.Items[0].RemainQuota)
	require.Equal(t, 3.0, *page.Items[0].RemainQuota)
	require.False(t, page.Items[0].UnlimitedQuota)
	require.Equal(t, "sk-abcd...5678", page.Items[0].KeyMasked)
	require.Equal(t, []string{"1.1.1.1", "2.2.2.2"}, page.Items[0].IPWhitelist)
	require.Equal(t, "disabled", page.Items[1].Status)
	require.True(t, page.Items[1].UnlimitedQuota)
	require.Nil(t, page.Items[1].RemainQuota)

	// Filter by status
	filtered, err := client.NewAPIListAPIKeys(context.Background(), server.URL, "", sess, UpstreamAPIKeyQuery{Status: "disabled"})
	require.NoError(t, err)
	require.Len(t, filtered.Items, 1)
	require.Equal(t, int64(11), filtered.Items[0].ID)

	// Create token (POST without data returns acknowledgement with ID=0 instead of guessing by name)
	quota := 12.5
	unlimited := false
	days := 7
	created, err := client.NewAPICreateAPIKey(context.Background(), server.URL, "", sess, UpstreamAPIKeyCreateRequest{
		Name: "prod-main", GroupName: "vip", Quota: &quota, UnlimitedQuota: &unlimited, ExpiresInDays: &days,
		IPWhitelist: []string{"10.0.0.1"},
	})
	require.NoError(t, err)
	require.NotNil(t, created)
	require.Zero(t, created.ID)
	require.Equal(t, float64(6250000), createdPayload["remain_quota"])
	require.Equal(t, false, createdPayload["unlimited_quota"])
	require.Equal(t, "vip", createdPayload["group"])

	// Status-only toggle uses ?status_only=true
	disabled := "disabled"
	updatedStatus, err := client.NewAPIUpdateAPIKey(context.Background(), server.URL, "", sess, 10, UpstreamAPIKeyUpdateRequest{Status: &disabled})
	require.NoError(t, err)
	require.True(t, statusOnlyCalled.Load())
	require.Equal(t, "disabled", updatedStatus.Status)

	// Metadata-only edit on active finite-quota key (even combined with disable) is refused to prevent live quota overwrite
	newName := "prod-renamed"
	statusOnlyCalled.Store(false)
	_, err = client.NewAPIUpdateAPIKey(context.Background(), server.URL, "", sess, 10, UpstreamAPIKeyUpdateRequest{Name: &newName})
	require.ErrorContains(t, err, "active finite-quota")
	_, err = client.NewAPIUpdateAPIKey(context.Background(), server.URL, "", sess, 10, UpstreamAPIKeyUpdateRequest{Name: &newName, Status: &disabled})
	require.ErrorContains(t, err, "active finite-quota")
	require.False(t, statusOnlyCalled.Load(), "refused combined edit must not prematurely disable the key")

	// Editing metadata with explicit remain_quota succeeds and preserves model_limits while applying status via status_only
	explicitRemain := 3.0
	_, err = client.NewAPIUpdateAPIKey(context.Background(), server.URL, "", sess, 10, UpstreamAPIKeyUpdateRequest{
		Name: &newName, Status: &disabled, RemainQuota: &explicitRemain,
	})
	require.NoError(t, err)
	require.Equal(t, "prod-renamed", fullUpdatePayload["name"])
	require.Equal(t, true, fullUpdatePayload["model_limits_enabled"])
	require.Equal(t, "gpt-4o", fullUpdatePayload["model_limits"])
	require.True(t, statusOnlyCalled.Load())

	// Reveal falls through masked GET /api/token/10 to POST /api/token/10/key and adds sk- prefix
	revealed, err := client.NewAPIRevealAPIKey(context.Background(), server.URL, "", sess, 10)
	require.NoError(t, err)
	require.Equal(t, "sk-demoRawKey9988", revealed)

	// Delete
	require.NoError(t, client.NewAPIDeleteAPIKey(context.Background(), server.URL, "", sess, 11))
	require.Equal(t, int64(11), deletedID.Load())

	// Redeem
	redeemRes, err := client.NewAPIRedeem(context.Background(), server.URL, "", sess, " TOPUP-CODE-1 ")
	require.NoError(t, err)
	require.Equal(t, 5.0, redeemRes.Value)
	require.NotNil(t, redeemRes.NewBalance)
	require.Equal(t, 10.0, *redeemRes.NewBalance)
}

func TestUpstreamChannelClientNewAPIBlocksRedirectsAndEnforcesURLCheck(t *testing.T) {
	var evilHits atomic.Int32
	evilServer := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})

	redirectServer := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evilServer.URL+"/steal", http.StatusFound)
	})

	client := newLocalUpstreamChannelClient()
	sess := &UpstreamChannelSession{AccessToken: "secret-sys-tok", UserID: 9, AuthKind: newAPIAuthKindToken}
	_, err := client.NewAPISelf(context.Background(), redirectServer.URL, "", sess)
	require.Error(t, err)
	require.Contains(t, err.Error(), "302")
	require.EqualValues(t, 0, evilHits.Load(), "cross-origin redirect must never be followed with credentials")

	// URL check rejects before dialing
	client.SetURLCheck(func(string) (string, error) {
		return "", errors.New("upstream site target rejected by URL security policy")
	})
	_, err = client.NewAPISelf(context.Background(), redirectServer.URL, "", sess)
	require.ErrorContains(t, err, "rejected by URL security policy")

	// Safe dial blocks loopback when allowPrivateTargets=false
	strictClient := NewUpstreamChannelClient()
	_, err = strictClient.NewAPIStatus(context.Background(), redirectServer.URL, "")
	require.Error(t, err)
}

func TestUpstreamChannelClientNewAPIReviewHardening(t *testing.T) {
	t.Run("requires HTTPS before sending credentials when outbound policy is wired", func(t *testing.T) {
		var authedHits atomic.Int32
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/status" {
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"system_name": "HTTP Public"}})
				return
			}
			authedHits.Add(1)
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"id": 1}})
		})
		client := newLocalUpstreamChannelClient()
		// Simulate AllowInsecureHTTP=true wired via SetOutboundURLPolicy: public status works, credentials rejected.
		client.SetURLCheck(func(raw string) (string, error) { return raw, nil })

		status, err := client.NewAPIStatus(context.Background(), server.URL, "")
		require.NoError(t, err)
		require.Equal(t, "HTTP Public", status.SystemName)

		_, err = client.NewAPILogin(context.Background(), server.URL, "alice", "pw", "", "")
		require.ErrorContains(t, err, "HTTPS")
		_, err = client.NewAPISelf(context.Background(), server.URL, "", &UpstreamChannelSession{
			AccessToken: "secret-tok", UserID: 9, AuthKind: newAPIAuthKindToken,
		})
		require.ErrorContains(t, err, "HTTPS")
		require.Zero(t, authedHits.Load())
	})

	t.Run("rejects malformed HTML delete, preserves protected notice/reveal 401, and rejects invalid redeem amount", func(t *testing.T) {
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodDelete && r.URL.Path == "/api/token/5":
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("<html><body>502 Bad Gateway</body></html>"))
			case r.Method == http.MethodGet && r.URL.Path == "/api/notice":
				writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "message": "expired session"})
			case r.Method == http.MethodGet && r.URL.Path == "/api/status":
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"system_name": "Demo"}})
			case r.URL.Path == "/api/token/9" || r.URL.Path == "/api/token/9/key" || r.URL.Path == "/api/token/":
				writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "message": "unauthorized"})
			case r.Method == http.MethodPost && r.URL.Path == "/api/user/topup":
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "ok", "data": "not-a-number"})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		client := newLocalUpstreamChannelClient()
		sess := &UpstreamChannelSession{AccessToken: "session=old", UserID: 7, AuthKind: newAPIAuthKindCookie}

		err := client.NewAPIDeleteAPIKey(context.Background(), server.URL, "", sess, 5)
		require.Error(t, err, "HTML 200 error page must never be treated as successful delete")

		_, err = client.NewAPIAnnouncements(context.Background(), server.URL, "", sess)
		require.Equal(t, http.StatusUnauthorized, upstreamHTTPStatus(err), "protected /api/notice 401 must surface for re-login")

		_, err = client.NewAPIRevealAPIKey(context.Background(), server.URL, "", sess, 9)
		require.Equal(t, http.StatusUnauthorized, upstreamHTTPStatus(err), "reveal 401 must surface for re-login")

		_, err = client.NewAPIRedeem(context.Background(), server.URL, "", sess, "CODE-1")
		require.ErrorContains(t, err, "refresh channel balance")
	})

	t.Run("serializes zero remain_quota, keeps remain_quota=0 finite, and paginates beyond page 1", func(t *testing.T) {
		var lastPut map[string]any
		server := upstreamTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/api/status":
				writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"quota_per_unit": 500000}})
			case r.Method == http.MethodGet && r.URL.Path == "/api/token/":
				if r.URL.Query().Get("p") == "2" {
					writeJSON(w, http.StatusOK, map[string]any{
						"success": true,
						"data": map[string]any{
							"total": 2,
							"items": []map[string]any{{
								"id": 101, "name": "page2-zero-key", "key": "k2", "status": 2,
								"remain_quota": 0, "used_quota": 5000000, "unlimited_quota": false, "group": "default",
							}},
						},
					})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{
					"success": true,
					"data": map[string]any{
						"total": 2,
						"items": []map[string]any{{
							"id": 1, "name": "page1-key", "key": "k1", "status": 1,
							"remain_quota": 500000, "used_quota": 0, "unlimited_quota": false, "group": "default",
						}},
					},
				})
			case r.Method == http.MethodGet && r.URL.Path == "/api/token/101":
				writeJSON(w, http.StatusOK, map[string]any{
					"success": true,
					"data": map[string]any{
						"id": 101, "name": "page2-zero-key", "status": 2,
						"remain_quota": 500000, "used_quota": 5000000, "unlimited_quota": false, "group": "default",
					},
				})
			case r.Method == http.MethodPut && r.URL.Path == "/api/token/":
				body, _ := io.ReadAll(r.Body)
				require.NoError(t, json.Unmarshal(body, &lastPut))
				writeJSON(w, http.StatusOK, map[string]any{"success": true})
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		})
		client := newLocalUpstreamChannelClient()
		sess := &UpstreamChannelSession{AccessToken: "tok", UserID: 7, AuthKind: newAPIAuthKindToken}

		page2, err := client.NewAPIListAPIKeys(context.Background(), server.URL, "", sess, UpstreamAPIKeyQuery{Page: 2, PageSize: 1})
		require.NoError(t, err)
		require.Equal(t, int64(2), page2.Total)
		require.Len(t, page2.Items, 1)
		require.Equal(t, int64(101), page2.Items[0].ID)
		require.NotNil(t, page2.Items[0].RemainQuota)
		require.Zero(t, *page2.Items[0].RemainQuota)
		rawJSON, err := json.Marshal(page2.Items[0])
		require.NoError(t, err)
		require.Contains(t, string(rawJSON), `"remain_quota":0`)

		zero := 0.0
		_, err = client.NewAPIUpdateAPIKey(context.Background(), server.URL, "", sess, 101, UpstreamAPIKeyUpdateRequest{RemainQuota: &zero})
		require.NoError(t, err)
		require.Equal(t, false, lastPut["unlimited_quota"], "remain_quota=0 without unlimited_quota must stay finite")
		require.Equal(t, float64(0), lastPut["remain_quota"])
	})
}
