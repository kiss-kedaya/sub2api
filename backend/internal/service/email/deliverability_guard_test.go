//go:build unit

package email

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsUnroutableDeliverabilityDomain(t *testing.T) {
	blocked := []string{
		"user@example.com",
		"user@sub.example.com",
		"user@EXAMPLE.ORG",
		"user@a.b.example.net",
		"probe@test.com",
		"probe@sub.test.com",
		"admin@localhost",
		"admin@localhost.localdomain",
		"user@foo.local",
		"user@foo.invalid",
		"user@foo.test",
		"user@foo.example",
		"Display Name <user@example.com>",
		"user@example.com.",
	}
	for _, rcpt := range blocked {
		require.True(t, IsUnroutableDeliverabilityDomain(rcpt), "expected blocked: %s", rcpt)
	}

	allowed := []string{
		"user@gmail.com",
		"user@qq.com",
		"user@163.com",
		"user@example-real.com",
		"user@mytest.com",
		"Display Name <alice@outlook.com>",
	}
	for _, rcpt := range allowed {
		require.False(t, IsUnroutableDeliverabilityDomain(rcpt), "expected allowed: %s", rcpt)
	}
}

func TestCheckRecipientDeliverability(t *testing.T) {
	var lookupCount atomic.Int32
	SetRecipientMXLookupForTest(func(_ context.Context, domain string) ([]*net.MX, error) {
		lookupCount.Add(1)
		switch domain {
		case "nullmx.org":
			return []*net.MX{{Host: ".", Pref: 0}}, nil
		case "nxdomain.org":
			return nil, &net.DNSError{Err: "no such host", Name: domain, IsNotFound: true}
		case "nomx.org":
			return nil, nil
		case "selfmx.org":
			return []*net.MX{
				{Host: "mail1.outbound.test.", Pref: 10},
				{Host: "mail2.outbound.test.", Pref: 20},
			}, nil
		case "mixedmx.org":
			return []*net.MX{
				{Host: "mail1.outbound.test.", Pref: 10},
				{Host: "mx.external.net.", Pref: 20},
			}, nil
		case "valid.org":
			return []*net.MX{{Host: "mx1.valid.org.", Pref: 10}}, nil
		case "transient.org":
			return nil, &net.DNSError{Err: "i/o timeout", Name: domain, IsTimeout: true, IsTemporary: true}
		default:
			return []*net.MX{{Host: "mx." + domain + ".", Pref: 10}}, nil
		}
	})
	t.Cleanup(func() { SetRecipientMXLookupForTest(nil) })

	ownHosts := map[string]struct{}{
		"mail1.outbound.test": {},
		"mail2.outbound.test": {},
	}

	// 1. Reserved RFC 2606 domain is rejected before any DNS lookup.
	err := CheckRecipientDeliverability(context.Background(), "attacker@example.com", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)
	require.Equal(t, int32(0), lookupCount.Load())

	// 2. Null MX (RFC 7505) rejected and cached.
	err = CheckRecipientDeliverability(context.Background(), "u@nullmx.org", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)
	require.Equal(t, int32(1), lookupCount.Load())
	err = CheckRecipientDeliverability(context.Background(), "u2@nullmx.org", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)
	require.Equal(t, int32(1), lookupCount.Load(), "negative Null MX result should be cached")

	// 3. NXDOMAIN rejected and cached.
	err = CheckRecipientDeliverability(context.Background(), "u@nxdomain.org", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)
	require.Equal(t, int32(2), lookupCount.Load())
	err = CheckRecipientDeliverability(context.Background(), "u2@nxdomain.org", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)
	require.Equal(t, int32(2), lookupCount.Load())

	// 4. Empty MX list rejected.
	err = CheckRecipientDeliverability(context.Background(), "u@nomx.org", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)

	// 5. Domain whose MX points exclusively to platform outbound-only relays is rejected.
	err = CheckRecipientDeliverability(context.Background(), "admin@selfmx.org", ownHosts)
	require.ErrorIs(t, err, ErrEmailRecipientUnroutable)
	// Same cached MX records without ownHosts match would be considered routable.
	err = CheckRecipientDeliverability(context.Background(), "admin@selfmx.org", nil)
	require.NoError(t, err)

	// 6. Mixed MX (own relay + external MX) is allowed.
	err = CheckRecipientDeliverability(context.Background(), "user@mixedmx.org", ownHosts)
	require.NoError(t, err)

	// 7. Valid external MX is allowed and cached.
	before := lookupCount.Load()
	err = CheckRecipientDeliverability(context.Background(), "alice@valid.org", ownHosts)
	require.NoError(t, err)
	err = CheckRecipientDeliverability(context.Background(), "bob@valid.org", ownHosts)
	require.NoError(t, err)
	require.Equal(t, before+1, lookupCount.Load(), "positive MX result should be cached")

	// 8. Transient DNS timeout fails open and is NOT cached.
	before = lookupCount.Load()
	err = CheckRecipientDeliverability(context.Background(), "alice@transient.org", ownHosts)
	require.NoError(t, err)
	err = CheckRecipientDeliverability(context.Background(), "bob@transient.org", ownHosts)
	require.NoError(t, err)
	require.Equal(t, before+2, lookupCount.Load(), "transient DNS errors must not be cached")
}

func TestClassifySMTPError_AndPublicMessage_RecipientUnroutable(t *testing.T) {
	wrapped := fmt.Errorf("send failed: %w", ErrEmailRecipientUnroutable)
	class, recipientOnly, cooldown := classifySMTPError(wrapped, "user@example.com")
	require.Equal(t, "recipient_invalid", class)
	require.True(t, recipientOnly)
	require.Zero(t, cooldown)

	msg := CloudflareEmailPublicTestMessage(wrapped)
	require.True(t, strings.Contains(msg, "recipient email domain cannot receive mail"), msg)
}

func TestSendViaPlatformPool_RejectsUnroutableRecipientBeforeDialing(t *testing.T) {
	var cfHits atomic.Int32
	cfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"result":{"message_id":"msg_ok","delivered":["real@gmail.com"]}}`))
	}))
	defer cfServer.Close()

	prevPrivate := SMTPAllowPrivateTargetsFlag.Swap(true)
	SetCloudflareEmailAPIBaseURLForTest(cfServer.URL)
	SetRecipientMXLookupForTest(func(_ context.Context, domain string) ([]*net.MX, error) {
		switch domain {
		case "nullmx.org":
			return []*net.MX{{Host: ".", Pref: 0}}, nil
		case "selfmx.org":
			return []*net.MX{{Host: "mail1.outbound.test.", Pref: 10}}, nil
		case "gmail.com":
			return []*net.MX{{Host: "gmail-smtp-in.l.google.com.", Pref: 5}}, nil
		default:
			return nil, &net.DNSError{Err: "no such host", Name: domain, IsNotFound: true}
		}
	})
	t.Cleanup(func() {
		SMTPAllowPrivateTargetsFlag.Store(prevPrivate)
		SetCloudflareEmailAPIBaseURLForTest("")
		SetRecipientMXLookupForTest(nil)
	})

	repo := &countingSMTPSettingRepo{
		values: map[string]string{
			SettingKeySMTPRelays: `[
				{"id":"cf-primary","provider":"cloudflare","enabled":true,"priority":0,"weight":1,"account_id":"1234567890abcdef1234567890abcdef","password":"cf-token-value","from":"noreply@kedaya.ai","from_name":"Kedaya"},
				{"id":"smtp-backup","provider":"smtp","enabled":true,"priority":10,"weight":1,"host":"mail1.outbound.test","port":587,"from":"noreply@kedaya.ai"}
			]`,
		},
	}
	svc := NewEmailService(repo, nil)
	ctx := WithCloudflareEligibleEmail(context.Background())

	for _, badRcpt := range []string{"probe@example.com", "probe@nullmx.org", "admin@selfmx.org", "ghost@nxdomain.org"} {
		err := svc.SendEmail(ctx, badRcpt, "Verification Code", "<p>123456</p>")
		require.Error(t, err, "expected rejection for %s", badRcpt)
		require.True(t, errors.Is(err, ErrEmailRecipientUnroutable), "rcpt=%s err=%v", badRcpt, err)
	}
	require.Equal(t, int32(0), cfHits.Load(), "unroutable recipients must never hit Cloudflare Email Sending")

	// Verify relay health stayed pristine (0 cooldown, 0 failures) and valid recipient still delivers.
	statuses := svc.GetSMTPRelayStatuses(context.Background())
	require.Len(t, statuses, 2)
	require.True(t, statuses[0].Healthy)
	require.Equal(t, 0, statuses[0].SentLastHour)
	require.True(t, statuses[1].Healthy)

	err := svc.SendEmail(ctx, "real@gmail.com", "Verification Code", "<p>123456</p>")
	require.NoError(t, err)
	require.Equal(t, int32(1), cfHits.Load())
}
