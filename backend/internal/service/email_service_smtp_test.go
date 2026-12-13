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
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestMain 放行本机回环目标：这些用例全部连 127.0.0.1 上的假 SMTP 服务器，
// 而生产默认拒绝私网/回环（见 smtpCheckDialAddr）。
func TestMain(m *testing.M) {
	SetSMTPAllowPrivateTargetsForTest(true)
	// 管理面出站校验同样放行本机回环：风控"测试 Key"等用例用 httptest 本地
	// 服务验证业务语义；出站安全策略本身由 urlvalidator 与 admin_ssrf_entry_test
	// 显式覆盖（后者会自行关闭本开关）。
	restoreAdminOutbound := SetAdminOutboundAllowPrivateForTest(true)
	// 账号测试/模型同步的私网校验同理：许多用例用不可解析的假域名（*.example.com）
	// 或本机 httptest 服务，解析失败已按拒绝处理，所以默认放行；策略本身由
	// 显式关闭本开关的用例覆盖（见 upstream_model_sync_ssrf_test.go）。
	SetAccountTestAllowPrivateTargetsForTest(true)
	// Keep catalogue tests deterministic: the curated catalogue is fetched from
	// GitHub by default, and a reachable network must not change assertions
	// about models.dev sources. Individual tests seed their own source.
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

// newSMTPTestCert 生成 127.0.0.1/localhost 的自签证书及其信任池。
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

// fakeSMTPServer 是覆盖三种连接形态的最小 SMTP 服务器：
// 隐式 TLS（465 语义）、明文+STARTTLS（587 语义）、纯明文。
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
	prevPool := smtpTestRootCAs
	smtpTestRootCAs = pool
	t.Cleanup(func() { smtpTestRootCAs = prevPool })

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
			srv.serveUpgraded(tlsConn)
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

// serveUpgraded 复用命令循环处理 STARTTLS 升级后的会话（升级后不再提供 STARTTLS）。
func (srv *fakeSMTPServer) serveUpgraded(conn net.Conn) {
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	// net/smtp 在 StartTLS 成功后会重新发送 EHLO，直接进入命令循环即可。
	srv.serveCommands(reader, writer)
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

func smtpTestConfig(port int, useTLS bool) *SMTPConfig {
	return &SMTPConfig{
		Host:     "127.0.0.1",
		Port:     port,
		Username: "user",
		Password: "pass",
		From:     "noreply@example.com",
		FromName: "Test",
		UseTLS:   useTLS,
	}
}

// 465 语义：UseTLS=true + 隐式 TLS 服务器，原有路径保持可用。
func TestSMTPConnectionImplicitTLS(t *testing.T) {
	srv, port := startFakeSMTPServer(t, true, false)
	svc := &EmailService{}

	if err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(port, true)); err != nil {
		t.Fatalf("expected implicit TLS connection to succeed, got: %v", err)
	}
	if !srv.sawCommand("EHLO") {
		t.Fatal("expected server to receive EHLO")
	}
}

// 587 语义（#1470/#1488 核心场景）：UseTLS=true + 明文问候的 STARTTLS 服务器，
// 隐式 TLS 失败后必须自动降级为强制 STARTTLS 并成功。
func TestSMTPConnectionStartTLSFallbackWhenTLSEnabled(t *testing.T) {
	srv, port := startFakeSMTPServer(t, false, true)
	svc := &EmailService{}

	if err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(port, true)); err != nil {
		t.Fatalf("expected STARTTLS fallback to succeed, got: %v", err)
	}
	if !srv.sawCommand("STARTTLS") {
		t.Fatal("expected server to receive STARTTLS command")
	}
	if got := srv.conns.Load(); got < 2 {
		t.Fatalf("expected implicit TLS attempt before STARTTLS fallback (>=2 connections), got %d", got)
	}
}

// UseTLS=true 但服务器不支持 STARTTLS：必须报错，且绝不能把凭据发到明文连接上。
func TestSMTPConnectionMandatoryStartTLSRefusesPlaintext(t *testing.T) {
	srv, port := startFakeSMTPServer(t, false, false)
	svc := &EmailService{}

	err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(port, true))
	if err == nil {
		t.Fatal("expected error when server does not support STARTTLS")
	}
	if !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS-related error, got: %v", err)
	}
	if srv.sawCommand("AUTH") {
		t.Fatal("credentials must not be sent over plaintext when TLS is required")
	}
}

// UseTLS=false + 服务器支持 STARTTLS：测试连接与发送路径一致，机会式升级后认证成功。
// 这是 #1488 评论"测试连接不成功，发送测试邮件实际上能发"的回归用例。
func TestSMTPConnectionOpportunisticStartTLSWhenTLSDisabled(t *testing.T) {
	srv, port := startFakeSMTPServer(t, false, true)
	svc := &EmailService{}

	if err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(port, false)); err != nil {
		t.Fatalf("expected opportunistic STARTTLS test connection to succeed, got: %v", err)
	}
	if !srv.sawCommand("STARTTLS") {
		t.Fatal("expected test connection to upgrade via STARTTLS like the send path")
	}
}

// UseTLS=false + 服务器不支持 STARTTLS：保持明文直连（既有行为不回归）。
func TestSMTPConnectionPlainWhenNoStartTLS(t *testing.T) {
	srv, port := startFakeSMTPServer(t, false, false)
	svc := &EmailService{}

	if err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(port, false)); err != nil {
		t.Fatalf("expected plain connection to succeed, got: %v", err)
	}
	if srv.sawCommand("STARTTLS") {
		t.Fatal("did not expect STARTTLS command when server does not advertise it")
	}
}

// 发送路径全流程：UseTLS=true + STARTTLS 服务器（587 语义）完整走完 MAIL/RCPT/DATA。
func TestSendEmailWithConfigStartTLSFallback(t *testing.T) {
	srv, port := startFakeSMTPServer(t, false, true)
	svc := &EmailService{}

	err := svc.SendEmailWithConfig(smtpTestConfig(port, true), "rcpt@example.com", "subject", "<p>body</p>")
	if err != nil {
		t.Fatalf("expected send via STARTTLS fallback to succeed, got: %v", err)
	}
	if !srv.sawCommand("STARTTLS") {
		t.Fatal("expected send path to upgrade via STARTTLS")
	}
	if !srv.sawCommand("DATA") {
		t.Fatal("expected send path to reach DATA")
	}
}

// 发送路径全流程：UseTLS=true + 隐式 TLS 服务器（465 语义）保持既有行为。
func TestSendEmailWithConfigImplicitTLS(t *testing.T) {
	srv, port := startFakeSMTPServer(t, true, false)
	svc := &EmailService{}

	err := svc.SendEmailWithConfig(smtpTestConfig(port, true), "rcpt@example.com", "subject", "<p>body</p>")
	if err != nil {
		t.Fatalf("expected send via implicit TLS to succeed, got: %v", err)
	}
	if !srv.sawCommand("DATA") {
		t.Fatal("expected send path to reach DATA")
	}
}

func setTestSMTPDialRedirect(t *testing.T, fromAddr, toAddr string) {
	t.Helper()
	smtpTestDialHookMu.Lock()
	prev := smtpTestDialHook
	smtpTestDialHook = func(ctx context.Context, addr string) (net.Conn, error) {
		target := addr
		if addr == fromAddr {
			target = toAddr
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", target)
	}
	smtpTestDialHookMu.Unlock()
	t.Cleanup(func() {
		smtpTestDialHookMu.Lock()
		smtpTestDialHook = prev
		smtpTestDialHookMu.Unlock()
	})
}

// 587 端口 + UseTLS=true：必须优先走明文建连 + 强制 STARTTLS，绝不先发 TLS ClientHello，
// 单次连接即可完成握手与发信（消除 improper command pipelining after CONNECT）。
func TestSMTPPort587StartTLSFirstWithoutImplicitTLSProbe(t *testing.T) {
	srv, actualPort := startFakeSMTPServer(t, false, true)
	setTestSMTPDialRedirect(t, "127.0.0.1:587", fmt.Sprintf("127.0.0.1:%d", actualPort))

	svc := &EmailService{}
	cfg := smtpTestConfig(587, true)
	if err := svc.TestSMTPConnectionWithConfig(cfg); err != nil {
		t.Fatalf("expected port 587 STARTTLS test to succeed, got: %v", err)
	}
	if got := srv.conns.Load(); got != 1 {
		t.Fatalf("expected exactly 1 connection on port 587 (no implicit TLS probe), got %d", got)
	}
	if !srv.sawCommand("STARTTLS") {
		t.Fatal("expected STARTTLS command on port 587")
	}

	if err := svc.SendEmailWithConfig(cfg, "rcpt@example.com", "subject", "<p>body</p>"); err != nil {
		t.Fatalf("expected port 587 send to succeed, got: %v", err)
	}
	if got := srv.conns.Load(); got != 2 {
		t.Fatalf("expected exactly 1 additional connection for send (total 2), got %d", got)
	}
	if !srv.sawCommand("DATA") {
		t.Fatal("expected DATA command on port 587 send")
	}
}

// 25 端口 + UseTLS=true：同样优先走强制 STARTTLS，单次连接完成。
func TestSMTPPort25StartTLSFirstWithoutImplicitTLSProbe(t *testing.T) {
	srv, actualPort := startFakeSMTPServer(t, false, true)
	setTestSMTPDialRedirect(t, "127.0.0.1:25", fmt.Sprintf("127.0.0.1:%d", actualPort))

	svc := &EmailService{}
	if err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(25, true)); err != nil {
		t.Fatalf("expected port 25 STARTTLS test to succeed, got: %v", err)
	}
	if got := srv.conns.Load(); got != 1 {
		t.Fatalf("expected exactly 1 connection on port 25, got %d", got)
	}
	if !srv.sawCommand("STARTTLS") {
		t.Fatal("expected STARTTLS command on port 25")
	}
}

// 587 端口 + UseTLS=true 且服务器不支持 STARTTLS：必须单次拒绝，绝不回落明文或隐式 TLS。
func TestSMTPPort587MandatoryStartTLSRefusesPlaintextSingleConn(t *testing.T) {
	srv, actualPort := startFakeSMTPServer(t, false, false)
	setTestSMTPDialRedirect(t, "127.0.0.1:587", fmt.Sprintf("127.0.0.1:%d", actualPort))

	svc := &EmailService{}
	err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(587, true))
	if err == nil {
		t.Fatal("expected error when port 587 server does not support STARTTLS")
	}
	if !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS error, got: %v", err)
	}
	if srv.sawCommand("AUTH") {
		t.Fatal("must not send AUTH over plaintext")
	}
	if got := srv.conns.Load(); got != 1 {
		t.Fatalf("expected single connection refusal without retry, got %d", got)
	}
}

// 587 端口 + UseTLS=true 但远端是隐式 TLS（等待 ClientHello）：
// 初始明文问候探测必须在短超时 smtpGreetingProbeTimeout 内返回并回退到隐式 TLS，
// 绝不能阻塞整个 20s smtpIOTimeout。
func TestSMTPPort587ImplicitTLSFallbackUsesBoundedGreetingProbe(t *testing.T) {
	srv, actualPort := startFakeSMTPServer(t, true, false)
	setTestSMTPDialRedirect(t, "127.0.0.1:587", fmt.Sprintf("127.0.0.1:%d", actualPort))

	prevProbe := smtpGreetingProbeTimeout
	smtpGreetingProbeTimeout = 150 * time.Millisecond
	t.Cleanup(func() { smtpGreetingProbeTimeout = prevProbe })

	svc := &EmailService{}
	start := time.Now()
	if err := svc.SendEmailWithConfig(smtpTestConfig(587, true), "rcpt@example.com", "subject", "<p>body</p>"); err != nil {
		t.Fatalf("expected implicit-TLS fallback on port 587 to succeed, got: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("expected fast bounded greeting probe fallback, took %v", elapsed)
	}
	if !srv.sawCommand("DATA") {
		t.Fatal("expected DATA command after implicit-TLS fallback on port 587")
	}
}

// 服务器发 220 但 EHLO/HELO 均临时拒绝（421/451）时，必须保留协商错误，
// 绝不能误报为 errSMTPStartTLSNotSupported。
func TestSMTPStartTLSPreservesHelloNegotiationError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		r := bufio.NewReader(conn)
		w := bufio.NewWriter(conn)
		_, _ = w.WriteString("220 busy.test ESMTP\r\n")
		_ = w.Flush()
		for {
			line, readErr := r.ReadString('\n')
			if readErr != nil {
				return
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			if strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO") {
				_, _ = w.WriteString("421 4.7.0 server temporarily busy\r\n")
				_ = w.Flush()
				continue
			}
			return
		}
	}()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("expected TCPAddr")
	}
	setTestSMTPDialRedirect(t, "127.0.0.1:587", fmt.Sprintf("127.0.0.1:%d", tcpAddr.Port))

	svc := &EmailService{}
	gotErr := svc.TestSMTPConnectionWithConfig(smtpTestConfig(587, true))
	if gotErr == nil {
		t.Fatal("expected EHLO/HELO rejection error")
	}
	if errors.Is(gotErr, errSMTPStartTLSNotSupported) {
		t.Fatalf("must preserve EHLO/HELO error instead of errSMTPStartTLSNotSupported, got: %v", gotErr)
	}
	if !strings.Contains(gotErr.Error(), "421") {
		t.Fatalf("expected preserved 421 negotiation error, got: %v", gotErr)
	}
}

// 587 端口 + UseTLS=true 但远端明文 220 问候延迟超过 smtpGreetingProbeTimeout：
// 隐式 TLS 回退探测收到明文横幅（RecordHeaderError）后，必须自动按正常 I/O 超时重走强制 STARTTLS 并成功。
func TestSMTPPort587SlowPlaintextBannerRetriesMandatoryStartTLS(t *testing.T) {
	cert, pool := newSMTPTestCert(t)
	prevPool := smtpTestRootCAs
	smtpTestRootCAs = pool
	t.Cleanup(func() { smtpTestRootCAs = prevPool })

	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	var startTLSSaw atomic.Bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				// Simulate a slow greet_pause banner exceeding the short greeting probe timeout.
				time.Sleep(180 * time.Millisecond)
				w := bufio.NewWriter(c)
				if _, err := w.WriteString("220 slow-banner.test ESMTP\r\n"); err != nil {
					return
				}
				if err := w.Flush(); err != nil {
					return
				}
				r := bufio.NewReader(c)
				for {
					line, readErr := r.ReadString('\n')
					if readErr != nil {
						return
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO"):
						_, _ = w.WriteString("250-slow-banner.test\r\n250-STARTTLS\r\n250 AUTH PLAIN\r\n")
						_ = w.Flush()
					case upper == "STARTTLS":
						startTLSSaw.Store(true)
						_, _ = w.WriteString("220 ready\r\n")
						_ = w.Flush()
						tc := tls.Server(c, tlsCfg)
						if err := tc.Handshake(); err != nil {
							return
						}
						c = tc
						r = bufio.NewReader(c)
						w = bufio.NewWriter(c)
					case strings.HasPrefix(upper, "AUTH"):
						_, _ = w.WriteString("235 ok\r\n")
						_ = w.Flush()
					case upper == "QUIT":
						_, _ = w.WriteString("221 bye\r\n")
						_ = w.Flush()
						return
					default:
						_, _ = w.WriteString("250 ok\r\n")
						_ = w.Flush()
					}
				}
			}(conn)
		}
	}()

	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("expected TCPAddr")
	}
	setTestSMTPDialRedirect(t, "127.0.0.1:587", fmt.Sprintf("127.0.0.1:%d", tcpAddr.Port))

	prevProbe := smtpGreetingProbeTimeout
	smtpGreetingProbeTimeout = 60 * time.Millisecond
	t.Cleanup(func() { smtpGreetingProbeTimeout = prevProbe })

	svc := &EmailService{}
	if err := svc.TestSMTPConnectionWithConfig(smtpTestConfig(587, true)); err != nil {
		t.Fatalf("expected slow-banner port 587 STARTTLS to succeed after retry, got: %v", err)
	}
	if !startTLSSaw.Load() {
		t.Fatal("expected mandatory STARTTLS upgrade on slow-banner port 587")
	}
}
