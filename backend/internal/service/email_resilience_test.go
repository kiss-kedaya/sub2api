//go:build unit

package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// programmableSMTPServer is a lightweight test SMTP server that can return custom
// responses to AUTH / RCPT / DATA for failover, circuit-breaker, and error-class tests.
type programmableSMTPServer struct {
	listener     net.Listener
	mu           sync.RWMutex
	authResp     string
	mailResp     string
	rcptResp     string
	dataResp     string
	closeOnData  bool
	dataDelay    time.Duration
	onRcpt       func()
	onData       func()
	capturedMsgs []string

	conns atomic.Int64
	sent  atomic.Int64
	wg    sync.WaitGroup
}

func (s *programmableSMTPServer) setRcptResp(resp string) {
	s.mu.Lock()
	s.rcptResp = resp
	s.mu.Unlock()
}

func (s *programmableSMTPServer) lastMessage() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.capturedMsgs) == 0 {
		return ""
	}
	return s.capturedMsgs[len(s.capturedMsgs)-1]
}

func (s *programmableSMTPServer) responses() (authResp, mailResp, rcptResp, dataResp string, closeOnData bool, dataDelay time.Duration, onRcpt, onData func()) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.authResp, s.mailResp, s.rcptResp, s.dataResp, s.closeOnData, s.dataDelay, s.onRcpt, s.onData
}

func startProgrammableSMTPServer(t *testing.T, authResp, rcptResp, dataResp string) (*programmableSMTPServer, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &programmableSMTPServer{
		listener: ln,
		authResp: authResp,
		rcptResp: rcptResp,
		dataResp: dataResp,
	}
	if srv.authResp == "" {
		srv.authResp = "235 2.7.0 authentication successful"
	}
	if srv.rcptResp == "" {
		srv.rcptResp = "250 ok"
	}
	if srv.dataResp == "" {
		srv.dataResp = "250 message accepted"
	}
	t.Cleanup(func() {
		_ = ln.Close()
		srv.wg.Wait()
	})

	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srv.conns.Add(1)
			srv.wg.Add(1)
			go func(c net.Conn) {
				defer srv.wg.Done()
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				srv.handle(c)
			}(conn)
		}
	}()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return srv, tcpAddr.Port
}

func (s *programmableSMTPServer) handle(conn net.Conn) {
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	writeLine := func(line string) bool {
		if _, err := w.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return w.Flush() == nil
	}
	if !writeLine("220 test.smtp ESMTP ready") {
		return
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		upper := strings.ToUpper(strings.TrimSpace(line))
		authResp, mailResp, rcptResp, dataResp, closeOnData, dataDelay, onRcpt, onData := s.responses()
		if mailResp == "" {
			mailResp = "250 ok"
		}
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			if !(writeLine("250-test.smtp") && writeLine("250-AUTH PLAIN LOGIN") && writeLine("250 8BITMIME")) {
				return
			}
		case strings.HasPrefix(upper, "AUTH"):
			if !writeLine(authResp) {
				return
			}
		case strings.HasPrefix(upper, "MAIL"):
			if !writeLine(mailResp) {
				return
			}
		case strings.HasPrefix(upper, "RCPT"):
			if onRcpt != nil {
				onRcpt()
			}
			_, _, rcptResp, _, _, _, _, _ = s.responses()
			if !writeLine(rcptResp) {
				return
			}
		case upper == "DATA":
			if !writeLine("354 go ahead") {
				return
			}
			var bodyBuf strings.Builder
			for {
				dl, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dl, "\r\n") == "." {
					break
				}
				_, _ = bodyBuf.WriteString(dl)
			}
			if onData != nil {
				onData()
			}
			if dataDelay > 0 {
				time.Sleep(dataDelay)
			}
			if closeOnData {
				return
			}
			if !writeLine(dataResp) {
				return
			}
			if strings.HasPrefix(dataResp, "250") {
				s.mu.Lock()
				s.capturedMsgs = append(s.capturedMsgs, bodyBuf.String())
				s.mu.Unlock()
				s.sent.Add(1)
			}
		case upper == "QUIT":
			_ = writeLine("221 bye")
			return
		default:
			if !writeLine("250 ok") {
				return
			}
		}
	}
}

type countingSMTPSettingRepo struct {
	mu          sync.Mutex
	values      map[string]string
	getMultiCnt atomic.Int64
}

func (r *countingSMTPSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	v, err := r.GetValue(context.Background(), key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *countingSMTPSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *countingSMTPSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *countingSMTPSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.getMultiCnt.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *countingSMTPSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func (r *countingSMTPSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}

func (r *countingSMTPSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

func TestSMTPRelayPool_FailoverCircuitBreakerAndRecovery(t *testing.T) {
	// Primary rejects with 554 IP ban -> should trip 10m cooldown and immediately fail over to backup.
	primarySrv, primaryPort := startProgrammableSMTPServer(t, "", "554 5.7.1 IP banned by RBL", "")
	backupSrv, backupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID:       "backup-1",
			Name:     "Backup Relay",
			Enabled:  true,
			Priority: 10,
			Weight:   1,
			Host:     "127.0.0.1",
			Port:     backupPort,
			Username: "buser",
			Password: "test-backup-password",
			UseTLS:   false,
		},
	})
	require.NoError(t, err)

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:             "127.0.0.1",
		SettingKeySMTPPort:             strconv.Itoa(primaryPort),
		SettingKeySMTPUsername:         "puser",
		SettingKeySMTPPassword:         "test-primary-password",
		SettingKeySMTPFrom:             "noreply@example.com",
		SettingKeySMTPFromName:         "Sub2API",
		SettingKeySMTPUseTLS:           "false",
		SettingKeySMTPRelays:           string(relaysJSON),
		SettingKeySMTPDispatchStrategy: SMTPDispatchStrategyFailover,
	}}

	svc := NewEmailService(repo, nil)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	svc.ensureRelayPool().now = func() time.Time { return now }

	// 1st send: hits primary (554), fails over to backup and succeeds.
	require.NoError(t, svc.SendEmail(context.Background(), "user@example.com", "sub", "<p>hi</p>"))
	require.Equal(t, int64(1), primarySrv.conns.Load())
	require.Equal(t, int64(1), backupSrv.sent.Load())

	statuses := svc.GetSMTPRelayStatuses(context.Background())
	require.Len(t, statuses, 2)
	require.Equal(t, SMTPPrimaryRelayID, statuses[0].ID)
	require.False(t, statuses[0].Healthy)
	require.Equal(t, 1, statuses[0].ConsecutiveFailures)
	require.Equal(t, "ip_rejected", statuses[0].LastErrorClass)
	require.NotNil(t, statuses[0].CooldownUntil)
	require.Equal(t, now.Add(10*time.Minute), *statuses[0].CooldownUntil)
	require.True(t, statuses[1].Healthy)
	require.Equal(t, 1, statuses[1].SentLastHour)

	// 2nd send while primary is in cooldown: primary is skipped completely (still 1 conn), backup serves it.
	require.NoError(t, svc.SendEmail(context.Background(), "user2@example.com", "sub", "<p>hi</p>"))
	require.Equal(t, int64(1), primarySrv.conns.Load(), "primary must be skipped during cooldown")
	require.Equal(t, int64(2), backupSrv.sent.Load())

	// Advance past 10m cooldown and make primary healthy again -> primary resumes and clears failure counter.
	now = now.Add(11 * time.Minute)
	primarySrv.setRcptResp("250 ok")
	require.NoError(t, svc.SendEmail(context.Background(), "user3@example.com", "sub", "<p>hi</p>"))
	require.Equal(t, int64(1), primarySrv.sent.Load())
	statuses = svc.GetSMTPRelayStatuses(context.Background())
	require.True(t, statuses[0].Healthy)
	require.Equal(t, 0, statuses[0].ConsecutiveFailures)
	require.Nil(t, statuses[0].CooldownUntil)
}

func TestSMTPRelayPool_RecipientInvalidDoesNotFailoverOrTripBreaker(t *testing.T) {
	primarySrv, primaryPort := startProgrammableSMTPServer(t, "", "550 5.1.1 User unknown", "")
	backupSrv, backupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, _ := json.Marshal([]SMTPRelayConfig{
		{
			ID: "backup-1", Enabled: true, Priority: 10, Weight: 1,
			Host: "127.0.0.1", Port: backupPort, Username: "b", Password: "test-password",
		},
	})
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(primaryPort),
		SettingKeySMTPUsername: "p",
		SettingKeySMTPPassword: "test-password",
		SettingKeySMTPFrom:     "noreply@example.com",
		SettingKeySMTPRelays:   string(relaysJSON),
	}}
	svc := NewEmailService(repo, nil)

	err := svc.SendEmail(context.Background(), "missing@example.com", "sub", "<p>hi</p>")
	require.Error(t, err)
	require.Equal(t, int64(1), primarySrv.conns.Load())
	require.Equal(t, int64(0), backupSrv.conns.Load(), "recipient-only 550 5.1.1 must not fail over to backup")

	statuses := svc.GetSMTPRelayStatuses(context.Background())
	require.True(t, statuses[0].Healthy, "recipient-only rejection must not trip primary breaker")
	require.Equal(t, 0, statuses[0].ConsecutiveFailures)
}

func TestSMTPRelayPool_550RateLimitTriggersFailover(t *testing.T) {
	// Gmail 550-5.2.1 multi-line rate rejection MUST fail over to backup despite 550 code.
	_, primaryPort := startProgrammableSMTPServer(t, "", "550-5.2.1 The user you are trying to contact is receiving mail at a rate\r\n550 5.2.1 Please try again later", "")
	backupSrv, backupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, _ := json.Marshal([]SMTPRelayConfig{
		{
			ID: "backup-1", Enabled: true, Priority: 10, Weight: 1,
			Host: "127.0.0.1", Port: backupPort, Username: "b", Password: "test-password",
		},
	})
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(primaryPort),
		SettingKeySMTPUsername: "p",
		SettingKeySMTPPassword: "test-password",
		SettingKeySMTPFrom:     "noreply@example.com",
		SettingKeySMTPRelays:   string(relaysJSON),
	}}
	svc := NewEmailService(repo, nil)

	require.NoError(t, svc.SendEmail(context.Background(), "user@example.com", "sub", "<p>hi</p>"))
	require.Equal(t, int64(1), backupSrv.sent.Load())
	statuses := svc.GetSMTPRelayStatuses(context.Background())
	require.False(t, statuses[0].Healthy)
	require.Equal(t, "rate_or_policy", statuses[0].LastErrorClass)
}

func TestSMTPRelayPool_WeightedRoundRobinSamePriorityTier(t *testing.T) {
	srvA, portA := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	srvB, portB := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, _ := json.Marshal([]SMTPRelayConfig{
		{
			ID: "relay-a", Enabled: true, Priority: 5, Weight: 1,
			Host: "127.0.0.1", Port: portA, Username: "a", Password: "test-password", From: "noreply@example.com",
		},
		{
			ID: "relay-b", Enabled: true, Priority: 5, Weight: 2,
			Host: "127.0.0.1", Port: portB, Username: "b", Password: "test-password", From: "noreply@example.com",
		},
	})
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays:           string(relaysJSON),
		SettingKeySMTPDispatchStrategy: SMTPDispatchStrategyWeightedRoundRobin,
	}}
	svc := NewEmailService(repo, nil)

	for i := 0; i < 6; i++ {
		require.NoError(t, svc.SendEmail(context.Background(), "user@example.com", "sub", "<p>hi</p>"))
	}
	require.Equal(t, int64(2), srvA.sent.Load())
	require.Equal(t, int64(4), srvB.sent.Load())
}

func TestSMTPRelayPool_SmoothWeightedRoundRobinInterleavesTraffic(t *testing.T) {
	t.Run("equal weights > 1 strictly alternate instead of bursting", func(t *testing.T) {
		pool := newSMTPRelayPool()
		tier := []SMTPRelayConfig{
			{ID: "a", Host: "a.example.test", Port: 587, Weight: 3},
			{ID: "b", Host: "b.example.test", Port: 587, Weight: 3},
		}
		got := make([]string, 0, 6)
		for i := 0; i < 6; i++ {
			ordered := pool.orderTier(10, false, tier, SMTPDispatchStrategyWeightedRoundRobin)
			got = append(got, ordered[0].ID)
		}
		require.Equal(t, []string{"a", "b", "a", "b", "a", "b"}, got)
	})

	t.Run("5:1:1 smooth weighted sequence spreads picks without bursting 5 in a row", func(t *testing.T) {
		pool := newSMTPRelayPool()
		tier := []SMTPRelayConfig{
			{ID: "a", Host: "a.example.test", Port: 587, Weight: 5},
			{ID: "b", Host: "b.example.test", Port: 587, Weight: 1},
			{ID: "c", Host: "c.example.test", Port: 587, Weight: 1},
		}
		got := make([]string, 0, 7)
		for i := 0; i < 7; i++ {
			ordered := pool.orderTier(10, false, tier, SMTPDispatchStrategyWeightedRoundRobin)
			got = append(got, ordered[0].ID)
		}
		require.Equal(t, []string{"a", "a", "b", "a", "c", "a", "a"}, got)
	})
}

func TestSMTPRelayPool_PerRelayRateLimitAndTransactionalSoftCapBypass(t *testing.T) {
	srv, port := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, _ := json.Marshal([]SMTPRelayConfig{
		{
			ID: "relay-1", Enabled: true, Priority: 1, Weight: 1,
			Host: "127.0.0.1", Port: port, Username: "u", Password: "test-password",
			From: "noreply@example.com", MaxPerMinute: 2, MaxPerHour: 2,
		},
	})
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(relaysJSON),
	}}
	svc := NewEmailService(repo, nil)

	require.NoError(t, svc.SendEmail(context.Background(), "u1@example.com", "s", "<p>1</p>"))
	require.NoError(t, svc.SendEmail(context.Background(), "u2@example.com", "s", "<p>2</p>"))

	// 3rd non-transactional email hits soft cap and fails with ErrAllSMTPRelaysUnavailable.
	err := svc.SendEmail(context.Background(), "u3@example.com", "s", "<p>3</p>")
	require.ErrorIs(t, err, ErrAllSMTPRelaysUnavailable)
	require.Equal(t, int64(2), srv.sent.Load())

	// Transactional email bypasses soft cap so user verification codes are never blocked.
	require.NoError(t, svc.SendEmail(WithTransactionalEmail(context.Background()), "u4@example.com", "s", "<p>code</p>"))
	require.Equal(t, int64(3), srv.sent.Load())
}

func TestSMTPRelayPool_ConfigCacheAndInvalidation(t *testing.T) {
	_, port := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(port),
		SettingKeySMTPUsername: "u",
		SettingKeySMTPPassword: "test-password",
		SettingKeySMTPFrom:     "noreply@example.com",
	}}
	svc := NewEmailService(repo, nil)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	svc.ensureRelayPool().now = func() time.Time { return now }

	require.NoError(t, svc.SendEmail(context.Background(), "u1@example.com", "s", "<p>1</p>"))
	require.NoError(t, svc.SendEmail(context.Background(), "u2@example.com", "s", "<p>2</p>"))
	require.Equal(t, int64(1), repo.getMultiCnt.Load(), "SMTP config must be cached within 15s TTL")

	svc.InvalidateConfigCache()
	require.NoError(t, svc.SendEmail(context.Background(), "u3@example.com", "s", "<p>3</p>"))
	require.Equal(t, int64(2), repo.getMultiCnt.Load(), "InvalidateConfigCache must force immediate reload")
}

func TestEmailRateGuard_EventPoliciesSyntheticDomainsAndGlobalCap(t *testing.T) {
	srv, port := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(port),
		SettingKeySMTPUsername: "u",
		SettingKeySMTPPassword: "test-password",
		SettingKeySMTPFrom:     "noreply@example.com",
	}}
	emailSvc := NewEmailService(repo, nil)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	emailSvc.ensureRateGuard().now = func() time.Time { return now }
	emailSvc.ensureRelayPool().now = func() time.Time { return now }
	notifSvc := NewNotificationEmailService(repo, emailSvc)

	// 1. Transactional events are NEVER suppressed (even >10 rapid sends).
	for i := 0; i < 12; i++ {
		sent, err := notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
			Event:          NotificationEmailEventAuthVerifyCode,
			RecipientEmail: "tx@example.com",
			Variables:      map[string]string{"verification_code": "123456", "expires_in_minutes": "15"},
		})
		require.NoError(t, err)
		require.True(t, sent)
	}
	require.Equal(t, int64(12), srv.sent.Load())

	// 2. Synthetic/unroutable domains are fast-skipped for non-transactional events.
	for _, synthetic := range []string{
		"a@user.local", "b@oidc-connect.invalid", "c@foo.test", "d@bar.example", "e@localhost",
	} {
		sent, err := notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
			Event:          NotificationEmailEventCyberPolicyNotice,
			RecipientEmail: synthetic,
		})
		require.NoError(t, err)
		require.False(t, sent, "synthetic domain %s must be fast-skipped", synthetic)
	}
	require.Equal(t, int64(12), srv.sent.Load())

	// 3. cyber_policy_notice: 6h cooldown + max 2 per 24h.
	sent, err := notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.True(t, sent)

	// Within 6h -> suppressed (returns sent=false, err=nil).
	now = now.Add(2 * time.Hour)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.False(t, sent)

	// After 6h -> 2nd email passes.
	now = now.Add(5 * time.Hour)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.True(t, sent)

	// After another 6h (still within 24h) -> 3rd email suppressed by daily cap 2.
	now = now.Add(7 * time.Hour)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.False(t, sent)

	// 4. group.watch_status_black: 30m cooldown per (recipient, group_id) + per-recipient 10/24h safety cap.
	for g := 1; g <= 12; g++ {
		sent, err := notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
			Event:          NotificationEmailEventGroupWatchStatusBlack,
			RecipientEmail: "watcher@example.com",
			SourceType:     "group_watch",
			SourceID:       strconv.Itoa(g) + ":99",
			ReminderKey:    "k-" + strconv.Itoa(g),
		})
		require.NoError(t, err)
		if g <= 10 {
			require.True(t, sent, "group %d should pass before per-recipient cap 10", g)
		} else {
			require.False(t, sent, "group %d should be suppressed by per-recipient 10/24h cap", g)
		}
	}

	// Same group within 30m for the same recipient is suppressed; another recipient or group passes.
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventGroupWatchStatusBlack,
		RecipientEmail: "watcher2@example.com",
		SourceType:     "group_watch",
		SourceID:       "100:1",
		ReminderKey:    "flap-1",
	})
	require.NoError(t, err)
	require.True(t, sent)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventGroupWatchStatusBlack,
		RecipientEmail: "watcher2@example.com",
		SourceType:     "group_watch",
		SourceID:       "100:1",
		ReminderKey:    "flap-2",
	})
	require.NoError(t, err)
	require.False(t, sent, "same group within 30m must be suppressed")
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventGroupWatchStatusBlack,
		RecipientEmail: "watcher2@example.com",
		SourceType:     "group_watch",
		SourceID:       "200:1",
		ReminderKey:    "flap-3",
	})
	require.NoError(t, err)
	require.True(t, sent, "different group must not be blocked by group 100 cooldown")
}

type stubDistributedEmailGuardCache struct {
	EmailCache
	called  atomic.Int64
	allowed bool
	reason  string
	err     error
}

func (c *stubDistributedEmailGuardCache) CheckAndAcquireEmailGuard(
	_ context.Context,
	_ string, _ time.Duration,
	_ string, _ time.Duration, _ int,
	_ string, _ time.Duration, _ int,
) (bool, string, error) {
	c.called.Add(1)
	return c.allowed, c.reason, c.err
}

func TestEmailRateGuard_DistributedCacheAndFailSafeFallback(t *testing.T) {
	dist := &stubDistributedEmailGuardCache{allowed: false, reason: "cooldown"}
	emailSvc := NewEmailService(nil, dist)
	allowed, reason := emailSvc.checkEmailRateGuard(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "u@example.com",
	})
	require.False(t, allowed)
	require.Equal(t, "cooldown", reason)
	require.Equal(t, int64(1), dist.called.Load())

	// When distributed cache fails, fall back cleanly to in-process guard (never open floodgates).
	dist.err = errors.New("redis down")
	allowed1, _ := emailSvc.checkEmailRateGuard(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "fallback@example.com",
	})
	require.True(t, allowed1)
	allowed2, reason2 := emailSvc.checkEmailRateGuard(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "fallback@example.com",
	})
	require.False(t, allowed2)
	require.Equal(t, "cooldown", reason2)
}

func TestContentModeration_CyberPolicyCooldownAndNoDoubleEmailOnAutoBan(t *testing.T) {
	srv, port := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyRiskControlEnabled: "true",
		SettingKeyContentModerationConfig: `{
			"enabled": true,
			"all_groups": true,
			"email_on_hit": true,
			"email_cooldown_minutes": 180,
			"auto_ban_enabled": true,
			"ban_threshold": 1,
			"cyber_policy_exclude_from_ban_count": true
		}`,
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(port),
		SettingKeySMTPUsername: "u",
		SettingKeySMTPPassword: "test-password",
		SettingKeySMTPFrom:     "noreply@example.com",
	}}
	emailSvc := NewEmailService(settingRepo, nil)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	emailSvc.ensureRateGuard().now = func() time.Time { return now }
	_ = NewNotificationEmailService(settingRepo, emailSvc)

	repo := &cyberOrderingTestRepo{}
	svc := NewContentModerationService(settingRepo, repo, nil, nil, nil, nil, nil, emailSvc)

	// 1st cyber_policy hit -> log persisted + 1 email sent + UpdateLogEmailSent(true).
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-1",
		UserID:          10,
		UserEmail:       "target@example.com",
		Model:           "gpt-5",
		UpstreamMessage: "blocked",
	})
	require.Equal(t, int64(1), srv.sent.Load())
	require.Equal(t, []string{"create", "update_email_sent"}, repo.snapshot())

	// 2nd cyber_policy hit within 180m cooldown -> log still persisted, email suppressed, NO UpdateLogEmailSent.
	now = now.Add(30 * time.Minute)
	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-2",
		UserID:          10,
		UserEmail:       "target@example.com",
		Model:           "gpt-5",
		UpstreamMessage: "blocked again",
	})
	require.Equal(t, int64(1), srv.sent.Load(), "second cyber_policy hit in cooldown must not dial SMTP")
	require.Equal(t, []string{"create", "update_email_sent", "create"}, repo.snapshot())

	// Auto-ban path (sendFlaggedNotificationSideEffects with EmailOnHit=true & autoBanJustApplied=true)
	// must send ONLY account_disabled email (1 email, NOT violation + disabled back-to-back).
	uid := int64(20)
	logEntry := &ContentModerationLog{
		ID:        55,
		Flagged:   true,
		UserID:    &uid,
		UserEmail: "banned@example.com",
		CreatedAt: now,
	}
	cfg := defaultContentModerationConfig()
	cfg.EmailOnHit = true
	svc.sendFlaggedNotificationSideEffects(context.Background(), cfg, logEntry, true)
	require.True(t, logEntry.EmailSent)
	require.Equal(t, int64(2), srv.sent.Load(), "auto-ban must send only one email (account_disabled), not both")
	lastMsg := srv.lastMessage()
	lowerMsg := strings.ToLower(lastMsg)
	require.True(t, strings.Contains(lowerMsg, "account disabled") || strings.Contains(lastMsg, "账户已被禁用"),
		"auto-ban email must be the account-disabled notice, got: %s", lastMsg)
}

func TestEmailResilience_CodeRabbitEdgeCases(t *testing.T) {
	// 1. Echoed recipient address (angle-bracketed OR bare) containing "rate"/"quota"/"policy"
	// must still classify as recipient_invalid (no failover/no cooldown).
	cls, rcptOnly, cd := classifySMTPError(errors.New("smtp rcpt: 550 5.1.1 <rate-quota@example.com>: User unknown"), "rate-quota@example.com")
	require.Equal(t, "recipient_invalid", cls)
	require.True(t, rcptOnly)
	require.Zero(t, cd)

	cls, rcptOnly, cd = classifySMTPError(errors.New("smtp rcpt: 550 5.1.1 policy-user@example.com: User unknown"), "policy-user@example.com")
	require.Equal(t, "recipient_invalid", cls)
	require.True(t, rcptOnly)
	require.Zero(t, cd)

	// 1b. Relay-local 551 ("User not local") must allow failover, whereas explicit 551 unknown-mailbox stops failover.
	cls, rcptOnly, _ = classifySMTPError(errors.New("smtp rcpt: 551 User not local; please try <forward@other.example>"), "user@example.com")
	require.False(t, rcptOnly, "relay-local 551 must allow failover to backup relay")
	require.NotEqual(t, "recipient_invalid", cls)

	cls, rcptOnly, cd = classifySMTPError(errors.New("smtp rcpt: 551 5.1.1 User unknown"), "user@example.com")
	require.Equal(t, "recipient_invalid", cls)
	require.True(t, rcptOnly)
	require.Zero(t, cd)

	// 2. MAIL FROM 553 sender rejection must NOT be classified as recipient_invalid (must allow failover).
	cls, rcptOnly, _ = classifySMTPError(errors.New("smtp mail: 553 Sender address rejected: not owned by user"), "user@example.com")
	require.False(t, rcptOnly, "sender rejection on MAIL FROM must allow failover to next relay")
	require.NotEqual(t, "recipient_invalid", cls)

	// 3. In-process rate guard bounds live counters even when cooldowns map is empty (balance-low style).
	guard := newEmailRateGuard()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	guard.now = func() time.Time { return now }
	for i := 0; i < emailGuardInProcessMaxEntries+200; i++ {
		allowed, _ := guard.allowLocal("", 0, "", 0, 0, "gcap:"+strconv.Itoa(i), 24*time.Hour, 10)
		require.True(t, allowed)
	}
	require.Less(t, len(guard.counters), emailGuardInProcessMaxEntries, "live counters must be evicted to stay bounded")

	// 4. Concurrent capacity reservation enforces MaxPerMinute=1 while the primary slot is held in-flight.
	primaryInData := make(chan struct{})
	releasePrimaryData := make(chan struct{})
	var releasePrimaryOnce sync.Once
	releasePrimary := func() { releasePrimaryOnce.Do(func() { close(releasePrimaryData) }) }
	t.Cleanup(releasePrimary)

	var primaryEntered atomic.Bool
	slowSrv, slowPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	slowSrv.mu.Lock()
	slowSrv.onData = func() {
		if primaryEntered.CompareAndSwap(false, true) {
			close(primaryInData)
			<-releasePrimaryData
		}
	}
	slowSrv.mu.Unlock()
	backupSrv, backupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "r1", Name: "slow-cap-1", Enabled: true, Priority: 1, Weight: 1,
			Host: "127.0.0.1", Port: slowPort, Username: "u1", Password: "p1",
			From: "a@example.com", UseTLS: false, MaxPerMinute: 1, MaxPerHour: 100,
		},
		{
			ID: "r2", Name: "backup", Enabled: true, Priority: 2, Weight: 1,
			Host: "127.0.0.1", Port: backupPort, Username: "u2", Password: "p2",
			From: "a@example.com", UseTLS: false, MaxPerMinute: 10, MaxPerHour: 100,
		},
	})
	require.NoError(t, err)
	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(relaysJSON),
	}}
	emailSvc := NewEmailService(repo, nil)

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- emailSvc.SendEmail(context.Background(), "c@example.com", "sub", "body")
	}()
	select {
	case <-primaryInData:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for primary send to reach DATA")
	}
	// While primary is still in-flight holding its 1/min slot, the second send must route to backup and finish immediately.
	require.NoError(t, emailSvc.SendEmail(context.Background(), "c@example.com", "sub", "body"))
	require.Equal(t, int64(1), backupSrv.sent.Load(), "second concurrent send must complete on backup while primary slot is held")
	require.Equal(t, int64(0), slowSrv.sent.Load(), "primary must still be held before release")

	releasePrimary()
	select {
	case err = <-firstDone:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for primary send to finish after release")
	}
	require.Equal(t, int64(1), slowSrv.sent.Load(), "MaxPerMinute=1 must cap concurrent admission on r1 to 1")

	// 5. Mid-attempt canceled caller ctx must NOT penalize relay health, cascade to backup, or leak the reserved slot.
	cancelPrimaryInRcpt := make(chan struct{})
	releaseCancelRcpt := make(chan struct{})
	var releaseCancelOnce sync.Once
	releaseCancel := func() { releaseCancelOnce.Do(func() { close(releaseCancelRcpt) }) }
	t.Cleanup(releaseCancel)

	var cancelRcptOnce atomic.Bool
	cancelPrimarySrv, cancelPrimaryPort := startProgrammableSMTPServer(t, "", "451 temporary error", "250 ok")
	cancelPrimarySrv.mu.Lock()
	cancelPrimarySrv.onRcpt = func() {
		if cancelRcptOnce.CompareAndSwap(false, true) {
			close(cancelPrimaryInRcpt)
			<-releaseCancelRcpt
		}
	}
	cancelPrimarySrv.mu.Unlock()
	cancelBackupSrv, cancelBackupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")

	cancelJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "c1", Name: "cancel-primary", Enabled: true, Priority: 1, Weight: 1,
			Host: "127.0.0.1", Port: cancelPrimaryPort, Username: "u1", Password: "p1",
			From: "a@example.com", UseTLS: false, MaxPerMinute: 1, MaxPerHour: 100,
		},
		{
			ID: "c2", Name: "cancel-backup", Enabled: true, Priority: 2, Weight: 1,
			Host: "127.0.0.1", Port: cancelBackupPort, Username: "u2", Password: "p2",
			From: "a@example.com", UseTLS: false, MaxPerMinute: 10, MaxPerHour: 100,
		},
	})
	require.NoError(t, err)
	cancelSvc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(cancelJSON),
	}}, nil)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- cancelSvc.SendEmail(canceledCtx, "c@example.com", "sub", "body")
	}()
	select {
	case <-cancelPrimaryInRcpt:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for primary RCPT")
	}
	cancel()
	releaseCancel()
	select {
	case err = <-cancelDone:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for canceled SendEmail")
	}
	require.Equal(t, int64(0), cancelBackupSrv.conns.Load(), "mid-attempt cancellation must not fail over to backup")
	for _, st := range cancelSvc.GetSMTPRelayStatuses(context.Background()) {
		require.Equal(t, 0, st.ConsecutiveFailures, "mid-attempt canceled ctx must not trip failure count for %s", st.ID)
		require.True(t, st.Healthy, "mid-attempt canceled ctx must keep relay %s healthy", st.ID)
	}
	// Reserved slot must have been released so a subsequent live send succeeds on c1 (MaxPerMinute=1).
	cancelPrimarySrv.setRcptResp("250 ok")
	require.NoError(t, cancelSvc.SendEmail(context.Background(), "c@example.com", "sub", "body"))
	require.Equal(t, int64(1), cancelPrimarySrv.sent.Load(), "released slot must allow subsequent live send on c1")
	require.Equal(t, int64(0), cancelBackupSrv.sent.Load())

	// 6. Ambiguous post-DATA close (EOF OR unexpected positive 251 completion reply) must NOT fail over to backup.
	for _, tc := range []struct {
		name        string
		closeOnData bool
		dataResp    string
	}{
		{name: "eof", closeOnData: true, dataResp: "250 ok"},
		{name: "non250_positive_251", closeOnData: false, dataResp: "251 message queued for forwarding"},
	} {
		t.Run("ambiguous_"+tc.name, func(t *testing.T) {
			ambSrv, ambPort := startProgrammableSMTPServer(t, "", "250 ok", tc.dataResp)
			ambSrv.mu.Lock()
			ambSrv.closeOnData = tc.closeOnData
			ambSrv.mu.Unlock()
			dupBackupSrv, dupBackupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
			ambJSON, err := json.Marshal([]SMTPRelayConfig{
				{
					ID: "amb1", Name: "ambiguous", Enabled: true, Priority: 1, Weight: 1,
					Host: "127.0.0.1", Port: ambPort, Username: "u1", Password: "p1",
					From: "a@example.com", UseTLS: false,
				},
				{
					ID: "amb2", Name: "backup-must-not-run", Enabled: true, Priority: 2, Weight: 1,
					Host: "127.0.0.1", Port: dupBackupPort, Username: "u2", Password: "p2",
					From: "a@example.com", UseTLS: false,
				},
			})
			require.NoError(t, err)
			ambSvc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
				SettingKeySMTPRelays: string(ambJSON),
			}}, nil)
			err = ambSvc.SendEmail(context.Background(), "dup@example.com", "sub", "body")
			require.Error(t, err)
			require.True(t, isAmbiguousSMTPSubmissionError(err))
			require.Equal(t, int64(0), dupBackupSrv.conns.Load(), "must not fail over after ambiguous DATA close")
		})
	}

	// 6b. Per-relay clock refresh allows failover to a backup whose cooldown expires during primary's failure.
	var clockMu sync.Mutex
	fakeNow := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clockFailSrv, clockFailPort := startProgrammableSMTPServer(t, "", "451 primary slow fail", "250 ok")
	clockFailSrv.mu.Lock()
	clockFailSrv.onRcpt = func() {
		clockMu.Lock()
		fakeNow = fakeNow.Add(8 * time.Second)
		clockMu.Unlock()
	}
	clockFailSrv.mu.Unlock()
	clockBackupSrv, clockBackupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	clockJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "clk1", Name: "primary", Enabled: true, Priority: 1, Weight: 1,
			Host: "127.0.0.1", Port: clockFailPort, Username: "u1", Password: "p1",
			From: "a@example.com", UseTLS: false,
		},
		{
			ID: "clk2", Name: "backup", Enabled: true, Priority: 2, Weight: 1,
			Host: "127.0.0.1", Port: clockBackupPort, Username: "u2", Password: "p2",
			From: "a@example.com", UseTLS: false,
		},
	})
	require.NoError(t, err)
	clockSvc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(clockJSON),
	}}, nil)
	clockPool := clockSvc.ensureRelayPool()
	clockPool.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return fakeNow
	}
	// Pre-place clk2 in cooldown with only 5s left.
	clockPool.recordFailure(SMTPRelayConfig{ID: "clk2"}, "transport_error", 5*time.Second, fakeNow)
	require.NoError(t, clockSvc.SendEmail(context.Background(), "clock@example.com", "sub", "body"))
	require.Equal(t, int64(1), clockBackupSrv.sent.Load(), "backup whose cooldown expired during primary attempt must be used")

	// 7. Generation guard prevents a genuinely stale in-flight read from repopulating an invalidated cache.
	inFlightStarted := make(chan struct{})
	releaseRead := make(chan struct{})
	var releaseReadOnce sync.Once
	t.Cleanup(func() { releaseReadOnce.Do(func() { close(releaseRead) }) })
	genRepo := &blockingSMTPSettingRepo{
		countingSMTPSettingRepo: countingSMTPSettingRepo{
			values: map[string]string{SettingKeySMTPHost: "old.example.com", SettingKeySMTPPort: "587"},
		},
		onAfterFirstRead: func() {
			close(inFlightStarted)
			<-releaseRead
		},
	}
	genSvc := NewEmailService(genRepo, nil)
	doneCh := make(chan *SMTPConfig, 1)
	go func() {
		cfg, _ := genSvc.GetPrimarySMTPConfig(context.Background())
		doneCh <- cfg
	}()
	<-inFlightStarted
	genRepo.mu.Lock()
	genRepo.values[SettingKeySMTPHost] = "new.example.com"
	genRepo.mu.Unlock()
	genSvc.InvalidateConfigCache()
	releaseReadOnce.Do(func() { close(releaseRead) })
	inFlightCfg := <-doneCh
	require.NotNil(t, inFlightCfg)
	require.Equal(t, "old.example.com", inFlightCfg.Host, "in-flight read must have captured stale old host before blocking")
	freshCfg, err := genSvc.GetPrimarySMTPConfig(context.Background())
	require.NoError(t, err)
	require.Equal(t, "new.example.com", freshCfg.Host, "stale in-flight read must not repopulate invalidated cache")

	// 8. Malformed recipient must fail locally BEFORE reserving slots or tripping relay cooldowns,
	// and display-name recipient echoes must classify against the bare SMTP envelope address.
	valPrimarySrv, valPrimaryPort := startProgrammableSMTPServer(t, "", "550 5.1.1 policy-user@example.com: User unknown", "250 ok")
	valBackupSrv, valBackupPort := startProgrammableSMTPServer(t, "", "250 ok", "250 ok")
	valJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID: "val1", Name: "primary", Enabled: true, Priority: 1, Weight: 1,
			Host: "127.0.0.1", Port: valPrimaryPort, Username: "u1", Password: "p1",
			From: "a@example.com", UseTLS: false,
		},
		{
			ID: "val2", Name: "backup", Enabled: true, Priority: 2, Weight: 1,
			Host: "127.0.0.1", Port: valBackupPort, Username: "u2", Password: "p2",
			From: "a@example.com", UseTLS: false,
		},
	})
	require.NoError(t, err)
	valSvc := NewEmailService(&countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPRelays: string(valJSON),
	}}, nil)
	require.Error(t, valSvc.SendEmail(context.Background(), "not-a-valid-email", "sub", "body"))
	require.Error(t, valSvc.SendEmail(context.Background(), "a@example.com\r\nBcc:evil@example.com", "sub", "body"))
	require.Equal(t, int64(0), valPrimarySrv.conns.Load(), "malformed recipient must not dial primary relay")
	require.Equal(t, int64(0), valBackupSrv.conns.Load(), "malformed recipient must not dial backup relay")
	for _, st := range valSvc.GetSMTPRelayStatuses(context.Background()) {
		require.Equal(t, 0, st.ConsecutiveFailures, "malformed recipient must not penalize relay %s", st.ID)
		require.True(t, st.Healthy, "malformed recipient must keep relay %s healthy", st.ID)
	}
	// Display-name recipient whose bare envelope address contains "policy" must stop without failover or cooldown.
	require.Error(t, valSvc.SendEmail(context.Background(), "Example User <policy-user@example.com>", "sub", "body"))
	require.Equal(t, int64(1), valPrimarySrv.conns.Load())
	require.Equal(t, int64(0), valBackupSrv.conns.Load(), "permanent recipient rejection with display-name form must not fail over")
	for _, st := range valSvc.GetSMTPRelayStatuses(context.Background()) {
		require.Equal(t, 0, st.ConsecutiveFailures)
		require.True(t, st.Healthy)
	}
}

type blockingSMTPSettingRepo struct {
	countingSMTPSettingRepo
	firstDone        atomic.Bool
	onAfterFirstRead func()
}

func (r *blockingSMTPSettingRepo) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	res, err := r.countingSMTPSettingRepo.GetMultiple(ctx, keys)
	if r.onAfterFirstRead != nil && r.firstDone.CompareAndSwap(false, true) {
		r.onAfterFirstRead()
	}
	return res, err
}
