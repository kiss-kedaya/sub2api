//go:build unit

package email

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/stretchr/testify/require"
)

func withCloudflareTestEnv(t *testing.T, baseURL string) {
	t.Helper()
	prev := SMTPAllowPrivateTargetsFlag.Swap(true)
	SetCloudflareEmailAPIBaseURLForTest(baseURL)
	t.Cleanup(func() {
		SMTPAllowPrivateTargetsFlag.Store(prev)
		SetCloudflareEmailAPIBaseURLForTest("")
	})
}

func TestEmailService_CloudflareEmailSending_PayloadAndPlainText(t *testing.T) {
	var gotAuth string
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<msg-1@example.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
	}))
	defer srv.Close()
	withCloudflareTestEnv(t, srv.URL)

	const testToken = "cf-test-tok-001"
	svc := NewEmailService(nil, nil)
	err := svc.SendEmailWithConfigContext(context.Background(), &SMTPConfig{
		Provider:  EmailRelayProviderCloudflare,
		AccountID: "0123456789abcdef0123456789abcdef",
		Password:  testToken,
		From:      "noreply@example.test",
		FromName:  "Demo Site",
	}, "user@example.test", "Verify Code", `<html><head><style>body{color:red;}</style></head><body><h1>Code</h1><p>Your code is <b>123456</b> &amp; valid.</p></body></html>`)
	require.NoError(t, err)

	require.Equal(t, "Bearer "+testToken, gotAuth)
	require.Equal(t, "/accounts/0123456789abcdef0123456789abcdef/email/sending/send", gotPath)
	require.Equal(t, "user@example.test", gotBody["to"])
	require.Equal(t, "Verify Code", gotBody["subject"])
	fromObj, ok := gotBody["from"].(map[string]any)
	require.True(t, ok, "expected structured from object with address and name")
	require.Equal(t, "noreply@example.test", fromObj["address"])
	require.Equal(t, "Demo Site", fromObj["name"])
	require.Contains(t, gotBody["text"], "Code")
	require.Contains(t, gotBody["text"], "Your code is 123456 & valid.")
	require.NotContains(t, gotBody["text"], "color:red")
}

func TestEmailService_CloudflareTestConnection_VerifiesViaSuppressionsEndpoint(t *testing.T) {
	var gotMethod, gotPath, gotQuery, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":[]}`))
	}))
	defer srv.Close()
	withCloudflareTestEnv(t, srv.URL)

	const testToken = "cf-test-tok-002"
	svc := NewEmailService(nil, nil)
	err := svc.TestSMTPConnectionWithConfigContext(context.Background(), &SMTPConfig{
		Provider:  EmailRelayProviderCloudflare,
		AccountID: "0123456789abcdef0123456789abcdef",
		Password:  testToken,
		From:      "noreply@example.test",
	})
	require.NoError(t, err)
	require.Equal(t, http.MethodGet, gotMethod)
	require.Equal(t, "/accounts/0123456789abcdef0123456789abcdef/email/sending/suppressions", gotPath)
	require.Equal(t, "per_page=1", gotQuery)
	require.Equal(t, "Bearer "+testToken, gotAuth)
}

func TestEmailService_CloudflareDoesNotFollowRedirectWithBearerToken(t *testing.T) {
	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/steal", http.StatusFound)
	}))
	defer redirectSrv.Close()
	withCloudflareTestEnv(t, redirectSrv.URL)

	svc := NewEmailService(nil, nil)
	err := svc.TestSMTPConnectionWithConfigContext(context.Background(), &SMTPConfig{
		Provider:  EmailRelayProviderCloudflare,
		AccountID: "0123456789abcdef0123456789abcdef",
		Password:  "cf-secret-token-must-not-redirect",
	})
	require.Error(t, err)
	require.Zero(t, targetHits.Load(), "redirect must never be followed with Cloudflare Bearer token")
}

func TestEmailService_CloudflarePoolFailoverAndRecipientOnlyHandling(t *testing.T) {
	var callsA, callsB atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/accounts/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/email/sending/send":
			callsA.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10004,"message":"email.sending.error.throttled"}],"result":null}`))
		case "/accounts/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/email/sending/send":
			callsB.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@b.test>","delivered":["ok@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
		case "/accounts/cccccccccccccccccccccccccccccccc/email/sending/send":
			callsA.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10205,"message":"email.sending.error.email.recipient_suppressed"}],"result":null}`))
		case "/accounts/cccccccccccccccccccccccccccccccc/email/sending/suppressions":
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	withCloudflareTestEnv(t, srv.URL)

	// 1. Standalone Cloudflare pool (no primary SMTP): relay A throttled -> fails over to relay B.
	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID:        "cf-primary",
			Name:      "CF A",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-token-a",
			From:      "noreply@a.example.test",
		},
		{
			ID:        "cf-backup",
			Name:      "CF B",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Enabled:   true,
			Priority:  10,
			Weight:    1,
			Password:  "cf-token-b",
			From:      "noreply@b.example.test",
		},
	})
	require.NoError(t, err)

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(relaysJSON),
	}}
	svc := NewEmailService(repo, nil)

	// GetSMTPConfig must succeed even when primary SMTP host is empty.
	cfg, err := svc.GetSMTPConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, EmailRelayProviderCloudflare, cfg.Provider)
	require.Equal(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", cfg.AccountID)

	require.NoError(t, svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "ok@example.test", "Hello", "<p>Hi</p>"))
	require.Equal(t, int32(1), callsA.Load())
	require.Equal(t, int32(1), callsB.Load())

	// Relay A should now be in cooldown while Relay B is healthy with 1 sent.
	statuses := svc.GetSMTPRelayStatuses(context.Background())
	require.Len(t, statuses, 2)
	require.False(t, statuses[0].Healthy)
	require.Equal(t, "rate_or_policy", statuses[0].LastErrorClass)
	require.True(t, statuses[1].Healthy)
	require.Equal(t, 1, statuses[1].SentLastHour)

	// 2. Suppressed recipient (code 10205) must NOT fail over or penalize relay health.
	callsA.Store(0)
	callsB.Store(0)
	supRelaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID:        "cf-sup",
			Name:      "CF Sup",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "cccccccccccccccccccccccccccccccc",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-token-c",
			From:      "noreply@c.example.test",
		},
		{
			ID:        "cf-backup-unused",
			Name:      "CF B",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			Enabled:   true,
			Priority:  10,
			Weight:    1,
			Password:  "cf-token-b",
			From:      "noreply@b.example.test",
		},
	})
	require.NoError(t, err)

	supSvc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(supRelaysJSON),
	}}, nil)
	err = supSvc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "suppressed@example.test", "Hi", "<p>Hi</p>")
	require.Error(t, err)
	require.Equal(t, int32(1), callsA.Load())
	require.Equal(t, int32(0), callsB.Load(), "suppressed recipient must not trigger failover")
	supStatuses := supSvc.GetSMTPRelayStatuses(context.Background())
	require.True(t, supStatuses[0].Healthy, "suppressed recipient must not penalize relay health")
}

func TestEmailService_CloudflareAtRestEncryptionRoundTrip(t *testing.T) {
	cipher, err := atrest.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	atrest.Configure(cipher)
	t.Cleanup(atrest.Reset)

	raw, err := MarshalSMTPRelaysForStorage([]SMTPRelayConfig{
		{
			ID:        "cf-1",
			Name:      "Cloudflare Main",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "0123456789abcdef0123456789abcdef",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-top-secret-token-value",
			From:      "noreply@example.test",
		},
	})
	require.NoError(t, err)
	require.NotContains(t, raw, "cf-top-secret-token-value")
	require.Contains(t, raw, atrest.Prefix)
	require.Contains(t, raw, `"provider":"cloudflare"`)
	require.Contains(t, raw, `"account_id":"0123456789abcdef0123456789abcdef"`)

	parsed, err := ParseSMTPRelaysStrict(raw)
	require.NoError(t, err)
	require.Len(t, parsed, 1)
	require.Equal(t, EmailRelayProviderCloudflare, parsed[0].Provider)
	require.Equal(t, "0123456789abcdef0123456789abcdef", parsed[0].AccountID)
	require.Equal(t, "cf-top-secret-token-value", parsed[0].Password)
	require.Equal(t, "api.cloudflare.com", parsed[0].Host)
	require.Equal(t, 443, parsed[0].Port)
	require.True(t, parsed[0].UseTLS)
}

func TestEmailService_Cloudflare10205SenderSuppressionTriggersFailover(t *testing.T) {
	var primarySendCalls, backupSendCalls, suppressionsProbeCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/dddddddddddddddddddddddddddddddd/email/sending/send":
			primarySendCalls.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			// Cloudflare uses the same 10205 code/message for suppressed senders without "sender" in the message.
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10205,"message":"email.sending.error.email.recipient_suppressed"}],"result":null}`))
		case r.Method == http.MethodGet && r.URL.Path == "/accounts/dddddddddddddddddddddddddddddddd/email/sending/suppressions":
			suppressionsProbeCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":[{"address":"blocked-sender@example.test","direction":"from"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee/email/sending/send":
			backupSendCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok-backup@example.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	withCloudflareTestEnv(t, srv.URL)

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID:        "cf-suppressed-sender",
			Name:      "CF Primary",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "dddddddddddddddddddddddddddddddd",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-tok-d",
			From:      "blocked-sender@example.test",
		},
		{
			ID:        "cf-healthy-backup",
			Name:      "CF Backup",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
			Enabled:   true,
			Priority:  10,
			Weight:    1,
			Password:  "cf-tok-e",
			From:      "healthy-sender@example.test",
		},
	})
	require.NoError(t, err)

	svc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(relaysJSON),
	}}, nil)

	err = svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "user@example.test", "Code", "<p>999999</p>")
	require.NoError(t, err)
	require.Equal(t, int32(1), primarySendCalls.Load())
	require.Equal(t, int32(1), suppressionsProbeCalls.Load())
	require.Equal(t, int32(1), backupSendCalls.Load(), "suppressed sender must fail over to backup relay")

	statuses := svc.GetSMTPRelayStatuses(context.Background())
	require.Len(t, statuses, 2)
	require.False(t, statuses[0].Healthy, "suppressed sender relay must enter cooldown")
	require.Equal(t, "sender_suppressed", statuses[0].LastErrorClass)
	require.True(t, statuses[1].Healthy)
}

func TestEmailService_CloudflareHardening_2xxProbeFailOpenRetryAfterFromAndCooldownReset(t *testing.T) {
	t.Run("http 2xx success=false 10205 checks sender suppression and fails over", func(t *testing.T) {
		var probeCalls, backupCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/accounts/11111111111111111111111111111111/email/sending/send":
				// HTTP 200 with success=false and 10205 must run the same sender-suppression disambiguation.
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10205,"message":"email.sending.error.email.recipient_suppressed"}],"result":null}`))
			case r.Method == http.MethodGet && r.URL.Path == "/accounts/11111111111111111111111111111111/email/sending/suppressions":
				probeCalls.Add(1)
				_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":[{"address":"blocked@example.test","direction":"from"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/accounts/22222222222222222222222222222222/email/sending/send":
				backupCalls.Add(1)
				_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@b.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		withCloudflareTestEnv(t, srv.URL)

		relaysJSON, err := json.Marshal([]SMTPRelayConfig{
			{
				ID: "cf-2xx-10205", Name: "CF Primary", Provider: EmailRelayProviderCloudflare,
				AccountID: "11111111111111111111111111111111", Enabled: true, Priority: 0, Weight: 1,
				Password: "cf-token-1", From: "blocked@example.test",
			},
			{
				ID: "cf-backup", Name: "CF Backup", Provider: EmailRelayProviderCloudflare,
				AccountID: "22222222222222222222222222222222", Enabled: true, Priority: 10, Weight: 1,
				Password: "cf-token-2", From: "good@example.test",
			},
		})
		require.NoError(t, err)

		svc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: string(relaysJSON),
		}}, nil)
		require.NoError(t, svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "user@example.test", "Code", "<p>123</p>"))
		require.Equal(t, int32(1), probeCalls.Load())
		require.Equal(t, int32(1), backupCalls.Load())
		statuses := svc.GetSMTPRelayStatuses(context.Background())
		require.Equal(t, "sender_suppressed", statuses[0].LastErrorClass)
	})

	t.Run("10205 suppression probe failure fails open to backup relay", func(t *testing.T) {
		var probeCalls, backupCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/accounts/33333333333333333333333333333333/email/sending/send":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10205,"message":"email.sending.error.email.recipient_suppressed"}],"result":null}`))
			case r.Method == http.MethodGet && r.URL.Path == "/accounts/33333333333333333333333333333333/email/sending/suppressions":
				probeCalls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10002,"message":"temporary error"}]}`))
			case r.Method == http.MethodPost && r.URL.Path == "/accounts/44444444444444444444444444444444/email/sending/send":
				backupCalls.Add(1)
				_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@b.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		withCloudflareTestEnv(t, srv.URL)

		relaysJSON, err := json.Marshal([]SMTPRelayConfig{
			{
				ID: "cf-probe-err", Name: "CF Primary", Provider: EmailRelayProviderCloudflare,
				AccountID: "33333333333333333333333333333333", Enabled: true, Priority: 0, Weight: 1,
				Password: "cf-token-3", From: "sender@example.test",
			},
			{
				ID: "cf-backup", Name: "CF Backup", Provider: EmailRelayProviderCloudflare,
				AccountID: "44444444444444444444444444444444", Enabled: true, Priority: 10, Weight: 1,
				Password: "cf-token-4", From: "backup@example.test",
			},
		})
		require.NoError(t, err)

		svc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: string(relaysJSON),
		}}, nil)
		require.NoError(t, svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "user@example.test", "Code", "<p>123</p>"))
		require.Equal(t, int32(1), probeCalls.Load())
		require.Equal(t, int32(1), backupCalls.Load(), "probe error must fail open to failover instead of treating 10205 as recipient-only")
		statuses := svc.GetSMTPRelayStatuses(context.Background())
		require.False(t, statuses[0].Healthy)
		require.Equal(t, "cloudflare_api_error", statuses[0].LastErrorClass)
	})

	t.Run("429 Retry-After header is parsed clamped and honored as cooldown", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
		require.Equal(t, 5*time.Second, parseCloudflareRetryAfter("1", now))
		require.Equal(t, 45*time.Second, parseCloudflareRetryAfter("45", now))
		require.Equal(t, 10*time.Minute, parseCloudflareRetryAfter("9999", now))
		require.Equal(t, 90*time.Second, parseCloudflareRetryAfter(now.Add(90*time.Second).Format(http.TimeFormat), now))
		require.Zero(t, parseCloudflareRetryAfter("not-a-date", now))

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/accounts/55555555555555555555555555555555/email/sending/send":
				w.Header().Set("Retry-After", "45")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10004,"message":"throttled"}],"result":null}`))
			case "/accounts/66666666666666666666666666666666/email/sending/send":
				_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@b.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		withCloudflareTestEnv(t, srv.URL)

		relaysJSON, err := json.Marshal([]SMTPRelayConfig{
			{
				ID: "cf-rl", Name: "CF RateLimited", Provider: EmailRelayProviderCloudflare,
				AccountID: "55555555555555555555555555555555", Enabled: true, Priority: 0, Weight: 1,
				Password: "cf-token-5", From: "sender@example.test",
			},
			{
				ID: "cf-ok", Name: "CF Backup", Provider: EmailRelayProviderCloudflare,
				AccountID: "66666666666666666666666666666666", Enabled: true, Priority: 10, Weight: 1,
				Password: "cf-token-6", From: "backup@example.test",
			},
		})
		require.NoError(t, err)

		svc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: string(relaysJSON),
		}}, nil)
		svc.ensureRelayPool().now = func() time.Time { return now }

		require.NoError(t, svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "user@example.test", "Code", "<p>123</p>"))
		statuses := svc.GetSMTPRelayStatuses(context.Background())
		require.Len(t, statuses, 2)
		require.False(t, statuses[0].Healthy)
		require.NotNil(t, statuses[0].CooldownUntil)
		require.Equal(t, now.Add(45*time.Second), *statuses[0].CooldownUntil)
	})

	t.Run("cloudflare relay without explicit or primary from is treated as unconfigured", func(t *testing.T) {
		relaysJSON, err := json.Marshal([]SMTPRelayConfig{
			{
				ID: "cf-no-from", Name: "CF Missing From", Provider: EmailRelayProviderCloudflare,
				AccountID: "77777777777777777777777777777777", Enabled: true, Priority: 0, Weight: 1,
				Password: "cf-token-7", From: "",
			},
		})
		require.NoError(t, err)

		repo := &countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: string(relaysJSON),
		}}
		svc := NewEmailService(repo, nil)

		_, err = svc.GetSMTPConfig(context.Background())
		require.ErrorIs(t, err, ErrEmailNotConfigured)
		statuses := svc.GetSMTPRelayStatuses(context.Background())
		require.Len(t, statuses, 1)
		require.False(t, statuses[0].Healthy, "Cloudflare relay without From or primary fallback must not report healthy")

		// Once primary SMTP supplies a fallback From, the relay becomes configured.
		repo.mu.Lock()
		repo.values[SettingKeySMTPHost] = "smtp.example.test"
		repo.values[SettingKeySMTPFrom] = "fallback@example.test"
		repo.mu.Unlock()
		svc.InvalidateConfigCache()
		statuses = svc.GetSMTPRelayStatuses(context.Background())
		require.Len(t, statuses, 2)
		require.True(t, statuses[1].Healthy)
	})

	t.Run("fixing relay token or from clears active cooldown immediately after cache invalidation", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
		var primaryCalls, backupCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/accounts/88888888888888888888888888888888/email/sending/send":
				primaryCalls.Add(1)
				if r.Header.Get("Authorization") != "Bearer cf-good-token" {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10101,"message":"unauthorized"}],"result":null}`))
					return
				}
				_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@p.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			case "/accounts/99999999999999999999999999999999/email/sending/send":
				backupCalls.Add(1)
				_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@b.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()
		withCloudflareTestEnv(t, srv.URL)

		makeRelays := func(tok string) string {
			raw, err := json.Marshal([]SMTPRelayConfig{
				{
					ID: "cf-fixable", Name: "CF Primary", Provider: EmailRelayProviderCloudflare,
					AccountID: "88888888888888888888888888888888", Enabled: true, Priority: 0, Weight: 1,
					Password: tok, From: "noreply@example.test",
				},
				{
					ID: "cf-backup", Name: "CF Backup", Provider: EmailRelayProviderCloudflare,
					AccountID: "99999999999999999999999999999999", Enabled: true, Priority: 10, Weight: 1,
					Password: "cf-backup-token", From: "backup@example.test",
				},
			})
			require.NoError(t, err)
			return string(raw)
		}

		repo := &countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPRelays: makeRelays("cf-bad-token"),
		}}
		svc := NewEmailService(repo, nil)
		svc.ensureRelayPool().now = func() time.Time { return now }

		// 1st send fails 401 on primary (10m cooldown) and succeeds on backup.
		require.NoError(t, svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "user@example.test", "Code", "<p>1</p>"))
		require.Equal(t, int32(1), primaryCalls.Load())
		require.Equal(t, int32(1), backupCalls.Load())
		statuses := svc.GetSMTPRelayStatuses(context.Background())
		require.False(t, statuses[0].Healthy)
		require.Equal(t, 1, statuses[0].ConsecutiveFailures)

		// Unrelated config invalidation (unchanged relay credentials) preserves active cooldown.
		svc.InvalidateConfigCache()
		statuses = svc.GetSMTPRelayStatuses(context.Background())
		require.False(t, statuses[0].Healthy)

		// Saving a fixed token + invalidating cache immediately clears the 10m cooldown.
		repo.mu.Lock()
		repo.values[SettingKeySMTPRelays] = makeRelays("cf-good-token")
		repo.mu.Unlock()
		svc.InvalidateConfigCache()

		statuses = svc.GetSMTPRelayStatuses(context.Background())
		require.True(t, statuses[0].Healthy, "updated relay credentials must clear active cooldown immediately")
		require.Equal(t, 0, statuses[0].ConsecutiveFailures)
		require.Nil(t, statuses[0].CooldownUntil)

		require.NoError(t, svc.SendEmail(WithCloudflareEligibleEmail(context.Background()), "user@example.test", "Code", "<p>2</p>"))
		require.Equal(t, int32(2), primaryCalls.Load(), "fixed primary relay should serve immediately without waiting 10m")
		require.Equal(t, int32(1), backupCalls.Load())
	})
}

func TestEmailService_CloudflarePoolAuthOnlyScope(t *testing.T) {
	var cfCalls atomic.Int32
	var cfThrottle atomic.Bool
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/accounts/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/email/sending/send" {
			cfCalls.Add(1)
			if cfThrottle.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10004,"message":"throttled"}],"result":null}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<cf@ok.test>","delivered":["user@example.test"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer cfSrv.Close()
	withCloudflareTestEnv(t, cfSrv.URL)

	smtpSrv, smtpPort := startFakeSMTPServer(t, false, false)

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID:        "cf-auth-only",
			Name:      "CF Auth Primary",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-tok-auth",
			From:      "noreply@cf.example.test",
		},
	})
	require.NoError(t, err)

	// 1. Mixed pool: Priority-0 Cloudflare + Primary SMTP.
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     itoaForTest(smtpPort),
		SettingKeySMTPUsername: "smtp-user",
		SettingKeySMTPPassword: "smtp-pass",
		SettingKeySMTPFrom:     "noreply@smtp.example.test",
		SettingKeySMTPUseTLS:   "false",
		SettingKeySMTPRelays:   string(relaysJSON),
	}}
	cache := &subsiteEmailTestCache{}
	svc := NewEmailService(repo, cache)

	// Non-auth direct SendEmail and low-balance / notification-email alerts MUST skip Cloudflare and use SMTP.
	require.NoError(t, svc.SendEmail(context.Background(), "user@example.com", "Notice", "<p>hello</p>"))
	require.Equal(t, int32(0), cfCalls.Load(), "direct non-auth SendEmail must not use platform Cloudflare relay")
	require.Equal(t, int64(1), smtpSrv.conns.Load())

	_, err = SendTemplatedOrFallback(context.Background(), svc, nil, NotificationSendInput{
		Event:          NotificationEmailEventBalanceLow,
		RecipientEmail: "user@example.com",
		Variables:      map[string]string{"balance": "1.00", "threshold": "5.00"},
	}, TemplatedEmailFallback{
		Build: func() (string, string) { return "Balance Low", "<p>low</p>" },
	})
	require.NoError(t, err)
	require.Equal(t, int32(0), cfCalls.Load(), "balance.low notification must skip platform Cloudflare relay")
	require.Equal(t, int64(2), smtpSrv.conns.Load())

	_, err = SendTemplatedOrFallback(context.Background(), svc, nil, NotificationSendInput{
		Event:          NotificationEmailEventNotificationEmailVerifyCode,
		RecipientEmail: "user@example.com",
		Variables:      map[string]string{"verification_code": "111222", "expires_in_minutes": "15"},
	}, TemplatedEmailFallback{
		Build: func() (string, string) { return "Notify Code", "<p>111222</p>" },
	})
	require.NoError(t, err)
	require.Equal(t, int32(0), cfCalls.Load(), "notification_email.verify_code must skip platform Cloudflare relay")
	require.Equal(t, int64(3), smtpSrv.conns.Load())

	// Registration verification code & password reset MUST route through priority-0 Cloudflare relay.
	require.NoError(t, svc.SendVerifyCode(context.Background(), "reg@example.com", "Kedaya", "zh"))
	require.Equal(t, int32(1), cfCalls.Load(), "registration verify code must use platform Cloudflare relay")
	require.Equal(t, int64(3), smtpSrv.conns.Load())

	require.NoError(t, svc.SendPasswordResetEmail(context.Background(), "reset@example.com", "Kedaya", "https://example.com/reset-password", "zh"))
	require.Equal(t, int32(2), cfCalls.Load(), "password reset email must use platform Cloudflare relay")
	require.Equal(t, int64(3), smtpSrv.conns.Load())

	// When Cloudflare throttles on auth email, it fails over cleanly to standard SMTP.
	cfThrottle.Store(true)
	require.NoError(t, svc.SendVerifyCode(context.Background(), "reg2@example.com", "Kedaya", "zh"))
	require.Equal(t, int32(3), cfCalls.Load())
	require.Equal(t, int64(4), smtpSrv.conns.Load(), "throttled Cloudflare auth email must fail over to SMTP")

	// 2. Cloudflare-only pool (no SMTP): non-auth email returns ErrEmailNotConfigured without touching Cloudflare.
	cfThrottle.Store(false)
	cfCalls.Store(0)
	cfOnlySvc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(relaysJSON),
	}}, &subsiteEmailTestCache{})
	err = cfOnlySvc.SendEmail(context.Background(), "user@example.com", "Alert", "<p>alert</p>")
	require.ErrorIs(t, err, ErrEmailNotConfigured)
	require.Equal(t, int32(0), cfCalls.Load())

	require.NoError(t, cfOnlySvc.SendVerifyCode(context.Background(), "reg3@example.com", "Kedaya", "zh"))
	require.Equal(t, int32(1), cfCalls.Load())
}
