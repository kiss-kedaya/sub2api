//go:build unit

package email

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type inMemoryVerifyEmailCache struct {
	mu           sync.Mutex
	verifyCodes  map[string]*VerificationCodeData
	resetTokens  map[string]*PasswordResetTokenData
	resetCD      map[string]time.Time
	notifyCodes  map[string]*VerificationCodeData
	notifyCounts map[int64]int64
}

func newInMemoryVerifyEmailCache() *inMemoryVerifyEmailCache {
	return &inMemoryVerifyEmailCache{
		verifyCodes:  make(map[string]*VerificationCodeData),
		resetTokens:  make(map[string]*PasswordResetTokenData),
		resetCD:      make(map[string]time.Time),
		notifyCodes:  make(map[string]*VerificationCodeData),
		notifyCounts: make(map[int64]int64),
	}
}

func (c *inMemoryVerifyEmailCache) GetVerificationCode(_ context.Context, email string) (*VerificationCodeData, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.verifyCodes[email]
	if !ok || d == nil {
		return nil, errors.New("not found")
	}
	cp := *d
	cp.TriedRelayIDs = append([]string(nil), d.TriedRelayIDs...)
	return &cp, nil
}

func allowPrivateSMTPForTest(t *testing.T) {
	t.Helper()
	prev := SMTPAllowPrivateTargetsFlag.Swap(true)
	t.Cleanup(func() {
		SMTPAllowPrivateTargetsFlag.Store(prev)
	})
}

func appendTriedRelayID(existing []string, relayID string) []string {
	norm := strings.ToLower(strings.TrimSpace(relayID))
	if norm == "" {
		return existing
	}
	out := make([]string, 0, len(existing)+1)
	for _, id := range existing {
		idNorm := strings.ToLower(strings.TrimSpace(id))
		if idNorm == "" || idNorm == norm {
			continue
		}
		out = append(out, idNorm)
	}
	out = append(out, norm)
	if len(out) > maxTrackedTriedRelays {
		out = out[len(out)-maxTrackedTriedRelays:]
	}
	return out
}

func (c *inMemoryVerifyEmailCache) SetVerificationCode(ctx context.Context, email string, data *VerificationCodeData, _ time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *data
	cp.TriedRelayIDs = append([]string(nil), data.TriedRelayIDs...)
	c.verifyCodes[email] = &cp
	return nil
}

func (c *inMemoryVerifyEmailCache) DeleteVerificationCode(ctx context.Context, email string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.verifyCodes, email)
	return nil
}

func (c *inMemoryVerifyEmailCache) AppendVerificationCodeTriedRelay(ctx context.Context, email, expectedCode, relayID string, maxTracked int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.verifyCodes[email]
	if !ok || cur == nil || cur.Code != expectedCode {
		return nil
	}
	updated := appendTriedRelayID(cur.TriedRelayIDs, relayID)
	if maxTracked > 0 && len(updated) > maxTracked {
		updated = updated[len(updated)-maxTracked:]
	}
	cur.TriedRelayIDs = updated
	return nil
}

func (c *inMemoryVerifyEmailCache) AppendPasswordResetTokenTriedRelay(ctx context.Context, email, expectedToken, relayID string, maxTracked int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	cur, ok := c.resetTokens[email]
	if !ok || cur == nil || cur.Token != expectedToken {
		return nil
	}
	updated := appendTriedRelayID(cur.TriedRelayIDs, relayID)
	if maxTracked > 0 && len(updated) > maxTracked {
		updated = updated[len(updated)-maxTracked:]
	}
	cur.TriedRelayIDs = updated
	return nil
}

func (c *inMemoryVerifyEmailCache) ageVerificationCode(email string, delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.verifyCodes[email]; ok && d != nil {
		d.CreatedAt = d.CreatedAt.Add(-delta)
	}
}

func (c *inMemoryVerifyEmailCache) GetNotifyVerifyCode(_ context.Context, email string) (*VerificationCodeData, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.notifyCodes[email]
	if !ok || d == nil {
		return nil, errors.New("not found")
	}
	cp := *d
	return &cp, nil
}

func (c *inMemoryVerifyEmailCache) SetNotifyVerifyCode(_ context.Context, email string, data *VerificationCodeData, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *data
	c.notifyCodes[email] = &cp
	return nil
}

func (c *inMemoryVerifyEmailCache) DeleteNotifyVerifyCode(_ context.Context, email string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.notifyCodes, email)
	return nil
}

func (c *inMemoryVerifyEmailCache) GetPasswordResetToken(_ context.Context, email string) (*PasswordResetTokenData, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.resetTokens[email]
	if !ok || d == nil {
		return nil, errors.New("not found")
	}
	cp := *d
	cp.TriedRelayIDs = append([]string(nil), d.TriedRelayIDs...)
	return &cp, nil
}

func (c *inMemoryVerifyEmailCache) SetPasswordResetToken(_ context.Context, email string, data *PasswordResetTokenData, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := *data
	cp.TriedRelayIDs = append([]string(nil), data.TriedRelayIDs...)
	c.resetTokens[email] = &cp
	return nil
}

func (c *inMemoryVerifyEmailCache) DeletePasswordResetToken(_ context.Context, email string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.resetTokens, email)
	return nil
}

func (c *inMemoryVerifyEmailCache) IsPasswordResetEmailInCooldown(_ context.Context, email string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.resetCD[email]
	return ok && time.Now().Before(exp)
}

func (c *inMemoryVerifyEmailCache) SetPasswordResetEmailCooldown(_ context.Context, email string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetCD[email] = time.Now().Add(ttl)
	return nil
}

func (c *inMemoryVerifyEmailCache) IncrNotifyCodeUserRate(_ context.Context, userID int64, _ time.Duration) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.notifyCounts[userID]++
	return c.notifyCounts[userID], nil
}

func (c *inMemoryVerifyEmailCache) GetNotifyCodeUserRate(_ context.Context, userID int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.notifyCounts[userID], nil
}

func TestEmailService_SendVerifyCode_RotatesRelaysOnResend(t *testing.T) {
	var cfCalls atomic.Int32
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/accounts/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/email/sending/send" {
			cfCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<cf@ok.test>","delivered":["user@qq.com"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer cfSrv.Close()
	withCloudflareTestEnv(t, cfSrv.URL)

	smtpPrimary, primaryPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	smtpBackup, backupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "cf-primary", Name: "CF Primary", Provider: EmailRelayProviderCloudflare,
			AccountID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Enabled: true, Priority: 0, Weight: 1,
			Password: "cf-token", From: "noreply@example.test",
		},
		{
			ID: "smtp-backup", Name: "SMTP Backup", Provider: EmailRelayProviderSMTP,
			Enabled: true, Priority: 10, Weight: 1,
			Host: "127.0.0.1", Port: backupPort, Username: "b", Password: "p", From: "noreply@example.test",
		},
	})
	require.NoError(t, err)

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:             "127.0.0.1",
		SettingKeySMTPPort:             strconv.Itoa(primaryPort),
		SettingKeySMTPUsername:         "p",
		SettingKeySMTPPassword:         "p",
		SettingKeySMTPFrom:             "noreply@example.test",
		SettingKeySMTPUseTLS:           "false",
		SettingKeySMTPRelays:           string(relaysJSON),
		SettingKeySMTPDispatchStrategy: SMTPDispatchStrategyWeightedRoundRobin,
	}}
	cache := newInMemoryVerifyEmailCache()
	svc := NewEmailService(repo, cache)

	const recipient = "user@qq.com"

	// Attempt #1: fresh auth code MUST prefer Cloudflare at priority 0.
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(1), cfCalls.Load())
	require.Equal(t, int64(0), smtpPrimary.sent.Load())
	require.Equal(t, int64(0), smtpBackup.sent.Load())

	// Cooldown blocks immediate duplicate resend.
	require.ErrorIs(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"), ErrVerifyCodeTooFrequent)

	// Attempt #2 (resend after cooldown): rotates off cf-primary -> primary SMTP.
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(1), cfCalls.Load(), "first resend must rotate away from cf-primary")
	require.Equal(t, int64(1), smtpPrimary.sent.Load(), "first resend must use untried primary SMTP")
	require.Equal(t, int64(0), smtpBackup.sent.Load())

	// Attempt #3 (2nd resend): rotates off cf-primary & primary -> backup SMTP.
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(1), cfCalls.Load())
	require.Equal(t, int64(1), smtpPrimary.sent.Load())
	require.Equal(t, int64(1), smtpBackup.sent.Load(), "second resend must use untried backup SMTP")

	// Attempt #4 (all relays tried): wraps around to oldest-tried relay (cf-primary).
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(2), cfCalls.Load(), "after all relays are tried, resend falls back to oldest-tried relay")
}

func TestEmailService_SendVerifyCode_TwoSamePrioritySMTPRelaysRotateOnResend(t *testing.T) {
	allowPrivateSMTPForTest(t)
	srvA, portA := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	srvB, portB := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "relay-a", Enabled: true, Priority: 0, Weight: 10,
			Host: "127.0.0.1", Port: portA, Username: "a", Password: "p", From: "noreply@example.test",
		},
		{
			ID: "relay-b", Enabled: true, Priority: 0, Weight: 1,
			Host: "127.0.0.1", Port: portB, Username: "b", Password: "p", From: "noreply@example.test",
		},
	})
	require.NoError(t, err)

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays:           string(relaysJSON),
		SettingKeySMTPDispatchStrategy: SMTPDispatchStrategyWeightedRoundRobin,
	}}
	cache := newInMemoryVerifyEmailCache()
	svc := NewEmailService(repo, cache)

	const recipient = "same-tier@example.com"
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya"))
	require.Equal(t, int64(1), srvA.sent.Load(), "heavy-weight relay-a wins attempt #1")
	require.Equal(t, int64(0), srvB.sent.Load())

	// Even though relay-a has weight 10 vs relay-b weight 1, resend MUST pick untried relay-b.
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya"))
	require.Equal(t, int64(1), srvA.sent.Load())
	require.Equal(t, int64(1), srvB.sent.Load(), "resend must pick untried same-priority relay-b")
}

func TestEmailService_SendVerifyCode_RollbackOnDefinitiveFailureAndPreserveOnAmbiguous(t *testing.T) {
	allowPrivateSMTPForTest(t)
	t.Run("definitive failure on initial send deletes cache so user can retry immediately", func(t *testing.T) {
		failSrv, failPort := startProgrammableSMTPServer(t, "", "451 temporary failure", "")
		repo := &countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPHost:     "127.0.0.1",
			SettingKeySMTPPort:     strconv.Itoa(failPort),
			SettingKeySMTPUsername: "u",
			SettingKeySMTPPassword: "p",
			SettingKeySMTPFrom:     "noreply@example.test",
		}}
		cache := newInMemoryVerifyEmailCache()
		svc := NewEmailService(repo, cache)
		now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
		svc.ensureRelayPool().now = func() time.Time { return now }

		const recipient = "retry-now@example.com"
		err := svc.SendVerifyCode(context.Background(), recipient, "Kedaya")
		require.Error(t, err)
		_, cacheErr := cache.GetVerificationCode(context.Background(), recipient)
		require.Error(t, cacheErr, "definitive send failure must roll back cached code so user is not locked out for 60s")

		// Relay recovers; immediate retry (without waiting 60s) must succeed.
		failSrv.setRcptResp("250 ok")
		now = now.Add(time.Minute)
		require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya"))
		saved, cacheErr := cache.GetVerificationCode(context.Background(), recipient)
		require.NoError(t, cacheErr)
		require.Len(t, saved.Code, 6)
	})

	t.Run("definitive failure on resend restores previous valid code without triggering 60s lockout", func(t *testing.T) {
		srv, port := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
		repo := &countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPHost:     "127.0.0.1",
			SettingKeySMTPPort:     strconv.Itoa(port),
			SettingKeySMTPUsername: "u",
			SettingKeySMTPPassword: "p",
			SettingKeySMTPFrom:     "noreply@example.test",
		}}
		cache := newInMemoryVerifyEmailCache()
		svc := NewEmailService(repo, cache)
		now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
		svc.ensureRelayPool().now = func() time.Time { return now }

		const recipient = "restore-prev@example.com"
		require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya"))
		first, err := cache.GetVerificationCode(context.Background(), recipient)
		require.NoError(t, err)

		// Age past 60s cooldown, make relay fail definitively, attempt resend.
		cache.ageVerificationCode(recipient, 2*time.Minute)
		srv.setRcptResp("451 temporary failure")
		require.Error(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya"))

		// Previous code is still intact and verifiable if first email arrives late.
		restored, err := cache.GetVerificationCode(context.Background(), recipient)
		require.NoError(t, err)
		require.Equal(t, first.Code, restored.Code)

		// And user is NOT locked out for 60s when relay recovers.
		srv.setRcptResp("250 ok")
		now = now.Add(time.Minute)
		require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya"))
	})

	t.Run("ambiguous post-DATA close keeps new code in cache", func(t *testing.T) {
		ambSrv, ambPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
		ambSrv.mu.Lock()
		ambSrv.closeOnData = true
		ambSrv.mu.Unlock()

		repo := &countingSMTPSettingRepo{values: map[string]string{
			SettingKeySMTPHost:     "127.0.0.1",
			SettingKeySMTPPort:     strconv.Itoa(ambPort),
			SettingKeySMTPUsername: "u",
			SettingKeySMTPPassword: "p",
			SettingKeySMTPFrom:     "noreply@example.test",
		}}
		cache := newInMemoryVerifyEmailCache()
		svc := NewEmailService(repo, cache)

		const recipient = "ambiguous@example.com"
		err := svc.SendVerifyCode(context.Background(), recipient, "Kedaya")
		require.Error(t, err)
		require.True(t, IsAmbiguousSMTPSubmissionError(err))

		saved, cacheErr := cache.GetVerificationCode(context.Background(), recipient)
		require.NoError(t, cacheErr, "ambiguous submission may have delivered mail; code must stay verifiable")
		require.Len(t, saved.Code, 6)
	})
}

func TestEmailService_SendPasswordResetEmail_RotatesRelaysOnResendAndRollsBackNewToken(t *testing.T) {
	var cfCalls atomic.Int32
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/accounts/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/email/sending/send" {
			cfCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<cf@reset.test>","delivered":["reset@qq.com"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer cfSrv.Close()
	withCloudflareTestEnv(t, cfSrv.URL)

	smtpSrv, smtpPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "cf-reset", Name: "CF Reset", Provider: EmailRelayProviderCloudflare,
			AccountID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Enabled: true, Priority: 0, Weight: 1,
			Password: "cf-token", From: "noreply@example.test",
		},
	})
	require.NoError(t, err)

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(smtpPort),
		SettingKeySMTPUsername: "u",
		SettingKeySMTPPassword: "p",
		SettingKeySMTPFrom:     "noreply@example.test",
		SettingKeySMTPRelays:   string(relaysJSON),
	}}
	cache := newInMemoryVerifyEmailCache()
	svc := NewEmailService(repo, cache)

	// Attempt #1 uses Cloudflare.
	require.NoError(t, svc.SendPasswordResetEmail(context.Background(), "reset@qq.com", "Kedaya", "https://example.test/reset"))
	require.Equal(t, int32(1), cfCalls.Load())
	require.Equal(t, int64(0), smtpSrv.sent.Load())

	// Attempt #2 (resend) reuses the token and rotates to SMTP.
	require.NoError(t, svc.SendPasswordResetEmail(context.Background(), "reset@qq.com", "Kedaya", "https://example.test/reset"))
	require.Equal(t, int32(1), cfCalls.Load())
	require.Equal(t, int64(1), smtpSrv.sent.Load())

	// Definitive failure on brand-new token rolls back the token from cache.
	failSvc := NewEmailService(&countingSMTPSettingRepo{}, cache)
	require.Error(t, failSvc.SendPasswordResetEmail(context.Background(), "fail-reset@qq.com", "Kedaya", "https://example.test/reset"))
	_, tokenErr := cache.GetPasswordResetToken(context.Background(), "fail-reset@qq.com")
	require.Error(t, tokenErr)
}

func TestEmailService_TriedRelayHistory_NeverResurrectsConsumedCredentialsAndPreservesAttempts(t *testing.T) {
	cache := newInMemoryVerifyEmailCache()
	svc := NewEmailService(&countingSMTPSettingRepo{}, cache)

	// 1. Consumed verification code must NOT be recreated by late relay-history recording.
	const email = "race@example.com"
	require.NoError(t, cache.SetVerificationCode(context.Background(), email, &VerificationCodeData{
		Code:      "654321",
		Attempts:  2,
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(15 * time.Minute),
	}, 15*time.Minute))
	// Recording while active preserves Attempts and appends relay ID.
	svc.recordVerificationCodeDeliveredRelay(context.Background(), email, "654321", "cf-kedaya")
	active, err := cache.GetVerificationCode(context.Background(), email)
	require.NoError(t, err)
	require.Equal(t, 2, active.Attempts, "relay history update must preserve Attempts")
	require.Equal(t, []string{"cf-kedaya"}, active.TriedRelayIDs)

	// Once consumed/deleted, a late relay-history write must NOT recreate the code.
	require.NoError(t, cache.DeleteVerificationCode(context.Background(), email))
	svc.recordVerificationCodeDeliveredRelay(context.Background(), email, "654321", "mail2-new")
	_, err = cache.GetVerificationCode(context.Background(), email)
	require.Error(t, err, "consumed verification code must never be resurrected")

	// 2. Consumed password reset token must NOT be recreated either.
	const resetEmail = "reset-race@example.com"
	require.NoError(t, cache.SetPasswordResetToken(context.Background(), resetEmail, &PasswordResetTokenData{
		Token:     "tok-abc",
		CreatedAt: time.Now(),
	}, 30*time.Minute))
	require.NoError(t, cache.DeletePasswordResetToken(context.Background(), resetEmail))
	svc.recordPasswordResetTokenDeliveredRelay(context.Background(), resetEmail, "tok-abc", "cf-kedaya")
	_, err = cache.GetPasswordResetToken(context.Background(), resetEmail)
	require.Error(t, err, "consumed password reset token must never be resurrected")
}

func TestEmailService_RollbackUsesDetachedContextAndRetainsFullPoolHistory(t *testing.T) {
	cache := newInMemoryVerifyEmailCache()
	svc := NewEmailService(&countingSMTPSettingRepo{}, cache)

	const email = "ctx-canceled@example.com"
	require.NoError(t, cache.SetVerificationCode(context.Background(), email, &VerificationCodeData{
		Code:      "111222",
		CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(15 * time.Minute),
	}, 15*time.Minute))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.rollbackVerificationCodeOnSendFailure(canceledCtx, email, nil, errors.New("smtp failed"))
	_, err := cache.GetVerificationCode(context.Background(), email)
	require.Error(t, err, "rollback must still delete failed code even when caller ctx is canceled")

	// Full supported pool size (20 additional relays + Primary SMTP = 21) must be retained without dropping relay-1.
	var tried []string
	for i := 0; i < maxSMTPRelaysCount+1; i++ {
		tried = appendTriedRelayID(tried, "relay-"+strconv.Itoa(i))
	}
	require.Len(t, tried, maxSMTPRelaysCount+1)
	require.Equal(t, "relay-0", tried[0])
	require.Equal(t, "relay-"+strconv.Itoa(maxSMTPRelaysCount), tried[len(tried)-1])
}

func TestEmailService_SendVerifyCode_ResendPrefersFreshSenderDomainAndCloudflare(t *testing.T) {
	var cfDomainACalls, cfDomainBCalls atomic.Int32
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var payload struct {
			From any `json:"from"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		rawFrom, _ := json.Marshal(payload.From)
		if strings.Contains(string(rawFrom), "domain-a.test") {
			cfDomainACalls.Add(1)
		} else if strings.Contains(string(rawFrom), "domain-b.test") {
			cfDomainBCalls.Add(1)
		}
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<cf@ok.test>","delivered":["user@gmail.com"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
	}))
	defer cfSrv.Close()
	withCloudflareTestEnv(t, cfSrv.URL)

	smtpDomainA, portA := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	smtpDomainC, portC := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "cf-domain-a", Name: "CF Domain A", Provider: EmailRelayProviderCloudflare,
			AccountID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Enabled: true, Priority: 0, Weight: 1,
			Password: "cf-token", From: "noreply@domain-a.test",
		},
		{
			ID: "cf-domain-b", Name: "CF Domain B", Provider: EmailRelayProviderCloudflare,
			AccountID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Enabled: true, Priority: 5, Weight: 1,
			Password: "cf-token", From: "noreply@domain-b.test",
		},
		{
			ID: "smtp-domain-c", Name: "SMTP Domain C", Provider: EmailRelayProviderSMTP,
			Enabled: true, Priority: 90, Weight: 1,
			Host: "127.0.0.1", Port: portC, Username: "c", Password: "p", From: "mailer@domain-c.test",
		},
	})
	require.NoError(t, err)

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:             "127.0.0.1",
		SettingKeySMTPPort:             strconv.Itoa(portA),
		SettingKeySMTPUsername:         "a",
		SettingKeySMTPPassword:         "p",
		SettingKeySMTPFrom:             "noreply@domain-a.test",
		SettingKeySMTPUseTLS:           "false",
		SettingKeySMTPRelays:           string(relaysJSON),
		SettingKeySMTPDispatchStrategy: SMTPDispatchStrategyWeightedRoundRobin,
	}}
	cache := newInMemoryVerifyEmailCache()
	svc := NewEmailService(repo, cache)

	const recipient = "user@gmail.com"

	// Attempt #1: priority-0 Cloudflare relay on domain-a.test.
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(1), cfDomainACalls.Load())
	require.Equal(t, int32(0), cfDomainBCalls.Load())
	require.Equal(t, int64(0), smtpDomainA.sent.Load())
	require.Equal(t, int64(0), smtpDomainC.sent.Load())

	// Attempt #2 (resend): jumps over primary SMTP (same domain-a.test) and picks
	// untried Cloudflare relay on fresh sender domain domain-b.test.
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(1), cfDomainBCalls.Load(), "resend must prefer untried fresh-domain Cloudflare relay over same-domain SMTP")
	require.Equal(t, int64(0), smtpDomainA.sent.Load())

	// Attempt #3 (2nd resend): jumps over same-domain SMTP (domain-a.test) to fresh-domain SMTP (domain-c.test).
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int64(1), smtpDomainC.sent.Load(), "second resend must prefer untried fresh-domain SMTP before retrying already-tried sender domain")
	require.Equal(t, int64(0), smtpDomainA.sent.Load())

	// Attempt #4 (3rd resend): uses remaining untried relay on domain-a.test.
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int64(1), smtpDomainA.sent.Load())

	// Attempt #5 (all tried): wraps around to oldest-tried relay (cf-domain-a).
	cache.ageVerificationCode(recipient, 2*time.Minute)
	require.NoError(t, svc.SendVerifyCode(context.Background(), recipient, "Kedaya", "zh"))
	require.Equal(t, int32(2), cfDomainACalls.Load())
}

func TestIsPlatformEmailDeliveryConfiguredExcludesDisabledAndIncompleteRelays(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name   string
		relays []SMTPRelayConfig
		want   bool
	}{
		{
			name: "empty primary and disabled smtp relay",
			relays: []SMTPRelayConfig{
				{ID: "r1", Provider: EmailRelayProviderSMTP, Enabled: false, Host: "smtp.example.com", Port: 587, From: "noreply@example.com"},
			},
			want: false,
		},
		{
			name: "empty primary and incomplete smtp relay",
			relays: []SMTPRelayConfig{
				{ID: "r2", Provider: EmailRelayProviderSMTP, Enabled: true, Host: "", Port: 587, From: "noreply@example.com"},
			},
			want: false,
		},
		{
			name: "empty primary and incomplete cloudflare relay",
			relays: []SMTPRelayConfig{
				{ID: "r3", Provider: EmailRelayProviderCloudflare, Enabled: true, From: "noreply@example.com"},
			},
			want: false,
		},
		{
			name: "empty primary and enabled configured cloudflare relay",
			relays: []SMTPRelayConfig{
				{ID: "r4", Provider: EmailRelayProviderCloudflare, Enabled: true, AccountID: "0123456789abcdef0123456789abcdef", Password: "cf-token-fixture", From: "noreply@example.com"},
			},
			want: true,
		},
		{
			name: "empty primary and enabled configured smtp relay",
			relays: []SMTPRelayConfig{
				{ID: "r5", Provider: EmailRelayProviderSMTP, Enabled: true, Host: "smtp.example.com", Port: 587, From: "noreply@example.com"},
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.relays)
			require.NoError(t, err)
			repo := &emailAtRestSettingRepo{values: map[string]string{
				SettingKeySMTPRelays: string(raw),
			}}
			svc := NewEmailService(repo, &subsiteEmailTestCache{})
			require.Equal(t, tc.want, svc.IsPlatformEmailDeliveryConfigured(ctx))
		})
	}
}
