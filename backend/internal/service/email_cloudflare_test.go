//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/stretchr/testify/require"
)

func withCloudflareTestEnv(t *testing.T, baseURL string) {
	t.Helper()
	prev := smtpAllowPrivateTargets.Swap(true)
	SetCloudflareEmailAPIBaseURLForTest(baseURL)
	t.Cleanup(func() {
		smtpAllowPrivateTargets.Store(prev)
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

	require.NoError(t, svc.SendEmail(context.Background(), "ok@example.test", "Hello", "<p>Hi</p>"))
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
	err = supSvc.SendEmail(context.Background(), "suppressed@example.test", "Hi", "<p>Hi</p>")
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

	err = svc.SendEmail(context.Background(), "user@example.test", "Code", "<p>999999</p>")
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
