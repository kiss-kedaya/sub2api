//go:build unit

package service

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/stretchr/testify/require"
)

// TestMain enables loopback targets across package service unit tests for local
// fake SMTP/HTTP servers while production defaults deny private targets.
func TestMain(m *testing.M) {
	SetSMTPAllowPrivateTargetsForTest(true)
	restoreAdminOutbound := SetAdminOutboundAllowPrivateForTest(true)
	SetAccountTestAllowPrivateTargetsForTest(true)
	previousCatalogURL, hadCatalogURL := os.LookupEnv("SUB2API_MODEL_CATALOG_URL")
	_ = os.Setenv("SUB2API_MODEL_CATALOG_URL", "off")
	code := m.Run()
	if hadCatalogURL {
		_ = os.Setenv("SUB2API_MODEL_CATALOG_URL", previousCatalogURL)
	} else {
		_ = os.Unsetenv("SUB2API_MODEL_CATALOG_URL")
	}
	SetSMTPAllowPrivateTargetsForTest(false)
	SetAccountTestAllowPrivateTargetsForTest(false)
	restoreAdminOutbound()
	os.Exit(code)
}

func withCloudflareTestEnv(t *testing.T, baseURL string) {
	t.Helper()
	prev := smtpAllowPrivateTargets.Swap(true)
	SetCloudflareEmailAPIBaseURLForTest(baseURL)
	t.Cleanup(func() {
		smtpAllowPrivateTargets.Store(prev)
		SetCloudflareEmailAPIBaseURLForTest("")
	})
}

func newSMTPTestCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, pool
}

type fakeSMTPServer struct {
	listener          net.Listener
	tlsConfig         *tls.Config
	advertiseStartTLS bool

	mu       sync.Mutex
	commands []string
	conns    atomic.Int64
	wg       sync.WaitGroup
}

func startFakeSMTPServer(t *testing.T, implicitTLS, advertiseStartTLS bool) (*fakeSMTPServer, int) {
	t.Helper()
	cert, pool := newSMTPTestCert(t)
	prevPool := email.SetSMTPTestRootCAsForTest(pool)
	t.Cleanup(func() { email.SetSMTPTestRootCAsForTest(prevPool) })

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &fakeSMTPServer{
		listener:          listener,
		tlsConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		advertiseStartTLS: advertiseStartTLS,
	}
	if implicitTLS {
		srv.listener = tls.NewListener(listener, srv.tlsConfig)
	}
	t.Cleanup(func() {
		_ = srv.listener.Close()
		srv.wg.Wait()
	})

	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			conn, err := srv.listener.Accept()
			if err != nil {
				return
			}
			srv.conns.Add(1)
			srv.wg.Add(1)
			go func() {
				defer srv.wg.Done()
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				srv.serve(conn, srv.advertiseStartTLS)
			}()
		}
	}()

	port := mustType[*net.TCPAddr](t, listener.Addr()).Port
	return srv, port
}

func (srv *fakeSMTPServer) record(cmd string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.commands = append(srv.commands, cmd)
}

func (srv *fakeSMTPServer) sawCommand(prefix string) bool {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, cmd := range srv.commands {
		if strings.HasPrefix(strings.ToUpper(cmd), prefix) {
			return true
		}
	}
	return false
}

func (srv *fakeSMTPServer) serve(conn net.Conn, allowStartTLS bool) {
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	writeLine := func(line string) bool {
		if _, err := writer.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return writer.Flush() == nil
	}
	if !writeLine("220 fake.test ESMTP ready") {
		return
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		srv.record(cmd)
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			ok := writeLine("250-fake.test")
			if allowStartTLS {
				ok = ok && writeLine("250-STARTTLS")
			}
			if !ok || !writeLine("250-AUTH PLAIN LOGIN") || !writeLine("250 8BITMIME") {
				return
			}
		case upper == "STARTTLS" && allowStartTLS:
			if !writeLine("220 2.0.0 ready to start TLS") {
				return
			}
			tlsConn := tls.Server(conn, srv.tlsConfig)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			srv.serveCommands(bufio.NewReader(tlsConn), bufio.NewWriter(tlsConn))
			return
		case strings.HasPrefix(upper, "AUTH"):
			if !writeLine("235 2.7.0 authentication successful") {
				return
			}
		case strings.HasPrefix(upper, "MAIL"), strings.HasPrefix(upper, "RCPT"):
			if !writeLine("250 ok") {
				return
			}
		case upper == "DATA":
			if !writeLine("354 go ahead") {
				return
			}
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
			}
			if !writeLine("250 message accepted") {
				return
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

func (srv *fakeSMTPServer) serveCommands(reader *bufio.Reader, writer *bufio.Writer) {
	writeLine := func(line string) bool {
		if _, err := writer.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return writer.Flush() == nil
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		srv.record(cmd)
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			if !writeLine("250-fake.test") || !writeLine("250-AUTH PLAIN LOGIN") || !writeLine("250 8BITMIME") {
				return
			}
		case strings.HasPrefix(upper, "AUTH"):
			if !writeLine("235 2.7.0 authentication successful") {
				return
			}
		case strings.HasPrefix(upper, "MAIL"), strings.HasPrefix(upper, "RCPT"):
			if !writeLine("250 ok") {
				return
			}
		case upper == "DATA":
			if !writeLine("354 go ahead") {
				return
			}
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
			}
			if !writeLine("250 message accepted") {
				return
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

type programmableSMTPServer struct {
	listener     net.Listener
	mu           sync.RWMutex
	authResp     string
	rcptResp     string
	dataResp     string
	capturedMsgs []string

	conns atomic.Int64
	sent  atomic.Int64
	wg    sync.WaitGroup
}

func (s *programmableSMTPServer) lastMessage() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.capturedMsgs) == 0 {
		return ""
	}
	return s.capturedMsgs[len(s.capturedMsgs)-1]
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
		s.mu.RLock()
		authResp, rcptResp, dataResp := s.authResp, s.rcptResp, s.dataResp
		s.mu.RUnlock()
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			if !writeLine("250-test.smtp") || !writeLine("250-AUTH PLAIN LOGIN") || !writeLine("250 8BITMIME") {
				return
			}
		case strings.HasPrefix(upper, "AUTH"):
			if !writeLine(authResp) {
				return
			}
		case strings.HasPrefix(upper, "MAIL"):
			if !writeLine("250 ok") {
				return
			}
		case strings.HasPrefix(upper, "RCPT"):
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

type subsiteEmailTestUserRepo struct {
	userRepoStub
	usersByEmail map[string]*User
}

func (r *subsiteEmailTestUserRepo) GetByEmail(_ context.Context, addr string) (*User, error) {
	if u, ok := r.usersByEmail[strings.ToLower(strings.TrimSpace(addr))]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func (r *subsiteEmailTestUserRepo) ExistsByEmail(_ context.Context, _ string) (bool, error) {
	return false, nil
}

type subsiteEmailTestCache struct {
	emailCacheStub
}

func (c *subsiteEmailTestCache) GetVerificationCode(context.Context, string) (*VerificationCodeData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetVerificationCode(context.Context, string, *VerificationCodeData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) DeleteVerificationCode(context.Context, string) error {
	return nil
}

func (c *subsiteEmailTestCache) GetPasswordResetToken(context.Context, string) (*PasswordResetTokenData, error) {
	return nil, nil
}

func (c *subsiteEmailTestCache) SetPasswordResetToken(context.Context, string, *PasswordResetTokenData, time.Duration) error {
	return nil
}

func (c *subsiteEmailTestCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}

func (c *subsiteEmailTestCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
	return nil
}

type subsiteEmailSettingRepo struct {
	mu     sync.Mutex
	values map[string]string
}

func (r *subsiteEmailSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *subsiteEmailSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *subsiteEmailSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func (r *subsiteEmailSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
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

func (r *subsiteEmailSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]string)
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func (r *subsiteEmailSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}

func (r *subsiteEmailSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.values, key)
	return nil
}

type subsiteEmailTestRepo struct {
	*m3StubSubsiteRepo
}

func (r *subsiteEmailTestRepo) GetPrimaryActiveDomain(_ context.Context, _ int64) (string, error) {
	return "sub21.example.test", nil
}

func (r *subsiteEmailTestRepo) CreateAuditLog(_ context.Context, _ *SubsiteAuditLog) error {
	return nil
}

type resetTempPassSubsiteRepo struct {
	*subsiteEmailTestRepo
}

func (r *resetTempPassSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	for _, s := range r.subsites {
		if s != nil && s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *resetTempPassSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*SubsiteUserSummary, error) {
	if sid, ok := r.userSubsite[userID]; ok && sid != nil && *sid == subsiteID {
		return &SubsiteUserSummary{ID: userID, SubsiteID: subsiteID}, nil
	}
	return nil, ErrSubsiteUserNotMember
}

func (r *resetTempPassSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	if subsiteID == 21 {
		return "sub21.example.com", nil
	}
	return "", nil
}

type resetTempPassUserRepo struct {
	userRepoStub
	users map[int64]*User
}

func (r *resetTempPassUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func (r *resetTempPassUserRepo) Update(_ context.Context, u *User, _ UserUpdateFields) error {
	cp := *u
	r.users[u.ID] = &cp
	return nil
}

type totpSendTestUserRepo struct {
	userRepoStub
	users map[int64]*User
}

func (r *totpSendTestUserRepo) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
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

	repo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(smtpPort),
		SettingKeySMTPUsername: "smtp-user",
		SettingKeySMTPPassword: "smtp-pass",
		SettingKeySMTPFrom:     "noreply@smtp.example.test",
		SettingKeySMTPUseTLS:   "false",
		SettingKeySMTPRelays:   string(relaysJSON),
	}}
	cache := &subsiteEmailTestCache{}
	svc := NewEmailService(repo, cache)
	notifSvc := NewNotificationEmailService(repo, svc)

	require.NoError(t, svc.SendEmail(context.Background(), "user@example.com", "Notice", "<p>hello</p>"))
	require.Equal(t, int32(0), cfCalls.Load(), "direct non-auth SendEmail must not use platform Cloudflare relay")
	require.Equal(t, int64(1), smtpSrv.conns.Load())

	require.NoError(t, notifSvc.Send(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceLow,
		RecipientEmail: "user@example.com",
		Variables:      map[string]string{"balance": "1.00", "threshold": "5.00"},
	}))
	require.Equal(t, int32(0), cfCalls.Load(), "balance.low notification must skip platform Cloudflare relay")
	require.Equal(t, int64(2), smtpSrv.conns.Load())

	require.NoError(t, notifSvc.Send(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventNotificationEmailVerifyCode,
		RecipientEmail: "user@example.com",
		Variables:      map[string]string{"verification_code": "111222", "expires_in_minutes": "15"},
	}))
	require.Equal(t, int32(0), cfCalls.Load(), "notification_email.verify_code must skip platform Cloudflare relay")
	require.Equal(t, int64(3), smtpSrv.conns.Load())

	require.NoError(t, svc.SendVerifyCode(context.Background(), "reg@example.com", "Kedaya", "zh"))
	require.Equal(t, int32(1), cfCalls.Load(), "registration verify code must use platform Cloudflare relay")
	require.Equal(t, int64(3), smtpSrv.conns.Load())

	require.NoError(t, svc.SendPasswordResetEmail(context.Background(), "reset@example.com", "Kedaya", "https://example.com/reset-password", "zh"))
	require.Equal(t, int32(2), cfCalls.Load(), "password reset email must use platform Cloudflare relay")
	require.Equal(t, int64(3), smtpSrv.conns.Load())

	cfThrottle.Store(true)
	require.NoError(t, svc.SendVerifyCode(context.Background(), "reg2@example.com", "Kedaya", "zh"))
	require.Equal(t, int32(3), cfCalls.Load())
	require.Equal(t, int64(4), smtpSrv.conns.Load(), "throttled Cloudflare auth email must fail over to SMTP")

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
	emailSvc.core().SetRelayPoolNowForTest(func() time.Time { return now })
	notifSvc := NewNotificationEmailService(repo, emailSvc)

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

	sent, err := notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.True(t, sent)

	now = now.Add(2 * time.Hour)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.False(t, sent)

	now = now.Add(5 * time.Hour)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.True(t, sent)

	now = now.Add(7 * time.Hour)
	sent, err = notifSvc.SendDetailed(context.Background(), NotificationEmailSendInput{
		Event:          NotificationEmailEventCyberPolicyNotice,
		RecipientEmail: "cyber@example.com",
	})
	require.NoError(t, err)
	require.False(t, sent)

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

	svc.RecordCyberPolicyEvent(context.Background(), CyberPolicyRecordInput{
		RequestID:       "req-1",
		UserID:          10,
		UserEmail:       "target@example.com",
		Model:           "gpt-5",
		UpstreamMessage: "blocked",
	})
	require.Equal(t, int64(1), srv.sent.Load())
	require.Equal(t, []string{"create", "update_email_sent"}, repo.snapshot())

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

func TestEmailService_GetSMTPConfig_SubsiteResolutionAndFallback(t *testing.T) {
	ctx := context.Background()
	platformSettings := map[string]string{
		SettingKeySMTPHost:     "smtp.platform.example",
		SettingKeySMTPPort:     "587",
		SettingKeySMTPUsername: "plat-user",
		SettingKeySMTPPassword: "plat-password",
		SettingKeySMTPFrom:     "noreply@platform.example",
		SettingKeySMTPUseTLS:   "true",
	}

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, nil, nil, nil, nil)
	emailSvc := NewEmailService(&settingRepoStub{values: platformSettings}, nil)
	emailSvc.SetSubsiteSecurityReader(secSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 12, Status: SubsiteStatusActive, Domain: "sub12.example.test", DomainStatus: SubsiteDomainStatusActive,
	})

	got, err := emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.platform.example", got.Host)

	_, err = secSvc.UpdateSMTPConfig(ctx, 12, 120, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "smtp.sub12.example",
		SMTPPort:      465,
		SMTPUsername:  "sub12-user",
		SMTPFromEmail: "noreply@sub12.example.test",
		SMTPFromName:  "Sub12",
		SMTPUseTLS:    true,
		SMTPPassword:  "sub12-pass",
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	got, err = emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.sub12.example", got.Host)
	require.Equal(t, 465, got.Port)
	require.Equal(t, "sub12-pass", got.Password)

	_, err = secSvc.UpdateSMTPConfig(ctx, 12, 120, SubsiteSMTPUpdateInput{
		SMTPMode: SubsiteSMTPModeDisabled,
	}, "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	_, err = emailSvc.GetSMTPConfig(subCtx)
	require.ErrorIs(t, err, ErrEmailNotConfigured)

	_, err = secSvc.AdminResetOrDisableSecurity(ctx, 12, 1, SubsiteSecurityScopeSMTP, SubsiteSecurityAdminActionDisable, "spam", "198.51.100.1")
	require.NoError(t, err)
	secSvc.InvalidateLocalCache()

	got, err = emailSvc.GetSMTPConfig(subCtx)
	require.NoError(t, err)
	require.Equal(t, "smtp.platform.example", got.Host)

	secRepo.err = errors.New("db error")
	secSvc.InvalidateLocalCache()
	_, err = emailSvc.GetSMTPConfig(subCtx)
	require.Error(t, err)
}

func TestEmailQueueAndNotification_SubsiteSMTPPropagation(t *testing.T) {
	ctx := context.Background()
	platSrv, platPort := startFakeSMTPServer(t, false, false)
	subSrv, subPort := startFakeSMTPServer(t, false, false)

	platformSettings := map[string]string{
		SettingKeyRegistrationEnabled:  "true",
		SettingKeyEmailVerifyEnabled:   "true",
		SettingKeyPasswordResetEnabled: "true",
		SettingKeySMTPHost:             "127.0.0.1",
		SettingKeySMTPPort:             strconv.Itoa(platPort),
		SettingKeySMTPUsername:         "plat-user",
		SettingKeySMTPPassword:         "plat-pass",
		SettingKeySMTPFrom:             "noreply@platform.example",
		SettingKeySMTPUseTLS:           "false",
	}

	subID := int64(21)
	subUserID := int64(210)
	mainUserID := int64(211)
	subRepo := &subsiteEmailTestRepo{
		m3StubSubsiteRepo: &m3StubSubsiteRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, SiteName: "Sub21"},
			},
			userSubsite: map[int64]*int64{
				subUserID: &subID,
			},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)

	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	_, err := secSvc.UpdateSMTPConfig(ctx, subID, 900, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "sub21-user",
		SMTPFromEmail: "noreply@sub21.example",
		SMTPFromName:  "Sub21",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub21-pass",
	}, "198.51.100.1")
	require.NoError(t, err)

	settingRepo := &subsiteEmailSettingRepo{values: platformSettings}
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	emailSvc.SetSubsiteSecurityReader(secSvc)

	notifSvc := NewNotificationEmailService(settingRepo, emailSvc)
	notifSvc.SetSubsiteService(subSvc)

	queueSvc := NewEmailQueueService(emailSvc, 1)
	queueSvc.SetSubsiteService(subSvc)
	defer queueSvc.Stop()

	settingSvc := NewSettingService(settingRepo, &config.Config{})
	userRepo := &subsiteEmailTestUserRepo{
		usersByEmail: map[string]*User{
			"subuser@example.com":  {ID: subUserID, Email: "subuser@example.com", Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
			"mainuser@example.com": {ID: mainUserID, Email: "mainuser@example.com", Status: StatusActive, Role: RoleUser},
		},
	}
	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, emailSvc, nil, queueSvc, nil, nil, nil, nil)
	authSvc.SetSubsiteService(subSvc)

	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, Status: SubsiteStatusActive, Domain: "sub21.example.test", DomainStatus: SubsiteDomainStatusActive, SiteName: "Sub21",
	})

	_, err = authSvc.SendVerifyCodeAsync(subCtx, "newuser@example.com")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return subSrv.sawCommand("DATA")
	}, 5*time.Second, 20*time.Millisecond)
	require.False(t, platSrv.sawCommand("DATA"))

	prevSubConns := subSrv.conns.Load()
	err = notifSvc.Send(ctx, NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceLow,
		UserID:         subUserID,
		RecipientEmail: "subuser@example.com",
		RecipientName:  "SubUser",
		Variables:      map[string]string{"balance": "1.00", "threshold": "5.00"},
	})
	require.NoError(t, err)
	require.Greater(t, subSrv.conns.Load(), prevSubConns)
	require.False(t, platSrv.sawCommand("DATA"))

	prevSubConns = subSrv.conns.Load()
	err = authSvc.RequestPasswordResetAsync(ctx, "subuser@example.com", "https://main.example.test")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return subSrv.conns.Load() > prevSubConns
	}, 5*time.Second, 20*time.Millisecond)
	require.False(t, platSrv.sawCommand("DATA"))

	prevSubConns = subSrv.conns.Load()
	err = authSvc.RequestPasswordResetAsync(subCtx, "mainuser@example.com", "https://main.example.test")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return platSrv.sawCommand("DATA")
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, prevSubConns, subSrv.conns.Load())

	prevPlatConns := platSrv.conns.Load()
	prevSubConns = subSrv.conns.Load()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event:          NotificationEmailEventBalanceLow,
		UserID:         mainUserID,
		RecipientEmail: "mainuser@example.com",
		RecipientName:  "MainUser",
		Variables:      map[string]string{"balance": "1.00", "threshold": "5.00"},
	})
	require.NoError(t, err)
	require.Greater(t, platSrv.conns.Load(), prevPlatConns)
	require.Equal(t, prevSubConns, subSrv.conns.Load())

	prevPlatConns = platSrv.conns.Load()
	prevSubConns = subSrv.conns.Load()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event:          NotificationEmailEventTicketAdminNotify,
		UserID:         0,
		RecipientEmail: "admin@platform.example",
		RecipientName:  "PlatformAdmin",
		Variables:      map[string]string{"ticket_id": "101", "ticket_subject": "Help"},
	})
	require.NoError(t, err)
	require.Greater(t, platSrv.conns.Load(), prevPlatConns)
	require.Equal(t, prevSubConns, subSrv.conns.Load())

	prevPlatConns = platSrv.conns.Load()
	prevSubConns = subSrv.conns.Load()
	err = notifSvc.Send(subCtx, NotificationEmailSendInput{
		Event:          NotificationEmailEventAuthVerifyCode,
		UserID:         0,
		RecipientEmail: "signup@sub21.example.test",
		RecipientName:  "Signup",
		Variables:      map[string]string{"verification_code": "123456", "expires_in_minutes": "10"},
	})
	require.NoError(t, err)
	require.Greater(t, subSrv.conns.Load(), prevSubConns)
	require.Equal(t, prevPlatConns, platSrv.conns.Load())
}

func TestResetOwnerUserPassword_TempPasswordUsesSubsiteSMTP(t *testing.T) {
	ctx := context.Background()
	prev := smtpAllowPrivateTargets.Swap(true)
	t.Cleanup(func() { smtpAllowPrivateTargets.Store(prev) })
	platSrv, platPort := startFakeSMTPServer(t, false, false)
	subSrv, subPort := startFakeSMTPServer(t, false, false)

	platformSettings := map[string]string{
		SettingKeySMTPHost:     "127.0.0.1",
		SettingKeySMTPPort:     strconv.Itoa(platPort),
		SettingKeySMTPUsername: "plat-user",
		SettingKeySMTPPassword: "plat-pass",
		SettingKeySMTPFrom:     "noreply@platform.example",
		SettingKeySMTPUseTLS:   "false",
	}

	subID := int64(21)
	subUserID := int64(210)
	subsite := &Subsite{ID: subID, OwnerUserID: 900, Status: SubsiteStatusActive, SiteName: "Sub21"}
	subRepo := &resetTempPassSubsiteRepo{
		subsiteEmailTestRepo: &subsiteEmailTestRepo{
			m3StubSubsiteRepo: &m3StubSubsiteRepo{
				subsites:    map[int64]*Subsite{subID: subsite},
				userSubsite: map[int64]*int64{subUserID: &subID},
			},
		},
	}
	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	secRepo := newStubSubsiteSecurityRepo()
	secSvc := NewSubsiteSecurityService(secRepo, subSvc, nil, nil, nil)
	_, err := secSvc.UpdateSMTPConfig(ctx, subID, 900, SubsiteSMTPUpdateInput{
		SMTPMode:      SubsiteSMTPModeCustom,
		SMTPHost:      "127.0.0.1",
		SMTPPort:      subPort,
		SMTPUsername:  "sub21-user",
		SMTPFromEmail: "noreply@sub21.example",
		SMTPFromName:  "Sub21",
		SMTPUseTLS:    false,
		SMTPPassword:  "sub21-pass",
	}, "198.51.100.1")
	require.NoError(t, err)

	settingRepo := &subsiteEmailSettingRepo{values: platformSettings}
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	emailSvc.SetSubsiteSecurityReader(secSvc)

	userRepo := &resetTempPassUserRepo{
		users: map[int64]*User{
			subUserID: {ID: subUserID, Email: "subuser@example.com", Status: StatusActive, Role: RoleUser, SubsiteID: &subID},
		},
	}
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, emailSvc, nil, nil, nil, NewSettingService(settingRepo, &config.Config{}))

	_, err = consoleSvc.ResetOwnerUserPassword(ctx, subsite, subUserID, "temp_password", "user lost 2FA", "en")
	require.Error(t, err)
	require.Contains(t, err.Error(), "only reset_link mode is supported")
	require.Equal(t, int64(0), subSrv.conns.Load())
	require.Equal(t, int64(0), platSrv.conns.Load())

	res, err := consoleSvc.ResetOwnerUserPassword(ctx, subsite, subUserID, "reset_link", "user lost 2FA", "en")
	require.NoError(t, err)
	require.True(t, res.EmailSent)
	require.True(t, res.SessionsRevoked)
	require.Empty(t, res.TempPassword)
	require.Empty(t, res.ResetURL)
	require.GreaterOrEqual(t, subSrv.conns.Load(), int64(1))
	require.True(t, subSrv.sawCommand("DATA"))
	require.Equal(t, int64(0), platSrv.conns.Load())
}

func TestAuthService_SendVerifyCodeAsync_FailsFastWhenEmailNotConfiguredWithoutEnumeration(t *testing.T) {
	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyRegistrationEnabled: "true",
		SettingKeyEmailVerifyEnabled:  "true",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	queueSvc := NewEmailQueueService(emailSvc, 1)
	defer queueSvc.Stop()

	userRepo := &subsiteEmailTestUserRepo{
		usersByEmail: map[string]*User{
			"existing@example.com": {ID: 1, Email: "existing@example.com", Status: StatusActive, Role: RoleUser},
		},
	}
	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, emailSvc, nil, queueSvc, nil, nil, nil, nil)

	_, errExisting := authSvc.SendVerifyCodeAsync(context.Background(), "existing@example.com")
	require.ErrorIs(t, errExisting, ErrEmailNotConfigured)

	_, errFresh := authSvc.SendVerifyCodeAsync(context.Background(), "fresh@example.com")
	require.ErrorIs(t, errFresh, ErrEmailNotConfigured)
}

func TestAuthService_SendVerifyCodeAsync_AllowsPureCloudflareWithoutPrimarySMTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"errors":[],"result":{"message_id":"<ok@example.test>","delivered":["fresh@example.com"],"queued":[],"permanent_bounces":[],"suppressed_recipients":[]}}`))
	}))
	defer srv.Close()
	withCloudflareTestEnv(t, srv.URL)

	relaysJSON, err := json.Marshal([]SMTPRelayConfig{
		{
			ID:        "cf-auth-only",
			Name:      "CF Auth Only",
			Provider:  EmailRelayProviderCloudflare,
			AccountID: "0123456789abcdef0123456789abcdef",
			Enabled:   true,
			Priority:  0,
			Weight:    1,
			Password:  "cf-test-token-preflight",
			From:      "noreply@example.test",
		},
	})
	require.NoError(t, err)

	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyRegistrationEnabled: "true",
		SettingKeyEmailVerifyEnabled:  "true",
		SettingKeySMTPRelays:          string(relaysJSON),
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	queueSvc := NewEmailQueueService(emailSvc, 1)
	defer queueSvc.Stop()

	userRepo := &subsiteEmailTestUserRepo{usersByEmail: map[string]*User{}}
	authSvc := NewAuthService(nil, userRepo, nil, nil, &config.Config{}, settingSvc, emailSvc, nil, queueSvc, nil, nil, nil, nil)

	res, err := authSvc.SendVerifyCodeAsync(context.Background(), "fresh@example.com")
	require.NoError(t, err, "pure Cloudflare email delivery without primary SMTP must pass SendVerifyCodeAsync preflight")
	require.NotNil(t, res)
	require.Equal(t, 60, res.Countdown)
}

func TestTotpService_SendVerifyCode_FailsFastWhenEmailNotConfigured(t *testing.T) {
	settingRepo := &countingSMTPSettingRepo{values: map[string]string{
		SettingKeyEmailVerifyEnabled: "true",
	}}
	settingSvc := NewSettingService(settingRepo, &config.Config{})
	emailSvc := NewEmailService(settingRepo, &subsiteEmailTestCache{})
	queueSvc := NewEmailQueueService(emailSvc, 1)
	defer queueSvc.Stop()

	userRepo := &totpSendTestUserRepo{
		users: map[int64]*User{
			7: {ID: 7, Email: "totp-user@example.com", Status: StatusActive, Role: RoleUser},
		},
	}
	totpSvc := NewTotpService(userRepo, nil, nil, settingSvc, emailSvc, queueSvc)

	err := totpSvc.SendVerifyCode(context.Background(), 7, "zh")
	require.ErrorIs(t, err, ErrEmailNotConfigured)

	totpNoQueue := NewTotpService(userRepo, nil, nil, settingSvc, emailSvc, nil)
	err = totpNoQueue.SendVerifyCode(context.Background(), 7, "zh")
	require.ErrorIs(t, err, ErrServiceUnavailable)
}
