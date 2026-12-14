package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpsWSClientIPIgnoresSpoofedLeftmostXForwardedFor(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("SessionBindingContext with trusted proxy resolves rightmost untrusted hop", func(t *testing.T) {
		for _, trustForwarded := range []bool{true, false} {
			cfg := &config.Config{
				Server: config.ServerConfig{
					TrustedProxies:           []string{"127.0.0.1", "10.0.0.0/8"},
					TrustedProxiesConfigured: true,
				},
				Security: config.SecurityConfig{
					TrustForwardedIPForAPIKeyACL: trustForwarded,
				},
			}

			r := gin.New()
			require.NoError(t, r.SetTrustedProxies(cfg.Server.TrustedProxies))
			r.Use(servermiddleware.SessionBindingContext(cfg))
			var gotIP string
			r.GET("/ws", func(c *gin.Context) {
				gotIP = opsWSClientIP(c)
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/ws", nil)
			req.RemoteAddr = "127.0.0.1:43210"
			req.Header.Set("X-Forwarded-For", "1.2.3.4, 192.0.2.5, 203.0.113.9, 10.0.0.5")
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, "203.0.113.9", gotIP, "trustForwarded=%v must ignore spoofed left-most XFF", trustForwarded)
		}
	})

	t.Run("SessionBindingContext ignores XFF from untrusted direct peer", func(t *testing.T) {
		cfg := &config.Config{
			Server: config.ServerConfig{
				TrustedProxies:           []string{"127.0.0.1"},
				TrustedProxiesConfigured: true,
			},
			Security: config.SecurityConfig{
				TrustForwardedIPForAPIKeyACL: true,
			},
		}
		r := gin.New()
		require.NoError(t, r.SetTrustedProxies(cfg.Server.TrustedProxies))
		r.Use(servermiddleware.SessionBindingContext(cfg))
		var gotIP string
		r.GET("/ws", func(c *gin.Context) {
			gotIP = opsWSClientIP(c)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/ws", nil)
		req.RemoteAddr = "198.51.100.22:55555"
		req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.9")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "198.51.100.22", gotIP)
	})

	t.Run("Gin fallback without SessionBindingContext respects SetTrustedProxies", func(t *testing.T) {
		rTrusted := gin.New()
		require.NoError(t, rTrusted.SetTrustedProxies([]string{"127.0.0.1"}))
		var gotTrusted string
		rTrusted.GET("/ws", func(c *gin.Context) {
			gotTrusted = opsWSClientIP(c)
			c.Status(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodGet, "/ws", nil)
		req.RemoteAddr = "127.0.0.1:40000"
		req.Header.Set("X-Forwarded-For", "9.9.9.9, 203.0.113.42")
		rTrusted.ServeHTTP(httptest.NewRecorder(), req)
		require.Equal(t, "203.0.113.42", gotTrusted)

		rUntrusted := gin.New()
		require.NoError(t, rUntrusted.SetTrustedProxies(nil))
		var gotUntrusted string
		rUntrusted.GET("/ws", func(c *gin.Context) {
			gotUntrusted = opsWSClientIP(c)
			c.Status(http.StatusOK)
		})
		req2 := httptest.NewRequest(http.MethodGet, "/ws", nil)
		req2.RemoteAddr = "127.0.0.1:40000"
		req2.Header.Set("X-Forwarded-For", "9.9.9.9, 203.0.113.42")
		rUntrusted.ServeHTTP(httptest.NewRecorder(), req2)
		require.Equal(t, "127.0.0.1", gotUntrusted)
	})

	t.Run("OPS_WS_TRUST_PROXY=false ignores XFF even from trusted proxy peer", func(t *testing.T) {
		prev := opsWSProxyConfig
		opsWSProxyConfig = OpsWSProxyConfig{
			TrustProxy:   false,
			OriginPolicy: OriginPolicyPermissive,
		}
		t.Cleanup(func() { opsWSProxyConfig = prev })

		cfg := &config.Config{
			Server: config.ServerConfig{
				TrustedProxies:           []string{"127.0.0.1"},
				TrustedProxiesConfigured: true,
			},
		}
		r := gin.New()
		require.NoError(t, r.SetTrustedProxies(cfg.Server.TrustedProxies))
		r.Use(servermiddleware.SessionBindingContext(cfg))
		var gotIP string
		r.GET("/ws", func(c *gin.Context) {
			gotIP = opsWSClientIP(c)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/ws", nil)
		req.RemoteAddr = "127.0.0.1:41234"
		req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.55")
		r.ServeHTTP(httptest.NewRecorder(), req)
		require.Equal(t, "127.0.0.1", gotIP)
	})

	t.Run("explicit OPS_WS_TRUSTED_PROXIES walks XFF right-to-left and ignores spoofed left-most IP", func(t *testing.T) {
		prefixes, invalid := parseTrustedProxyList("10.0.0.0/8")
		require.Empty(t, invalid)
		prev := opsWSProxyConfig
		opsWSProxyConfig = OpsWSProxyConfig{
			TrustProxy:             true,
			TrustedProxies:         prefixes,
			TrustedProxiesExplicit: true,
			OriginPolicy:           OriginPolicyPermissive,
		}
		t.Cleanup(func() { opsWSProxyConfig = prev })

		// Server trusted_proxies only includes loopback, while OPS_WS_TRUSTED_PROXIES
		// explicitly trusts 10.0.0.0/8.
		cfg := &config.Config{
			Server: config.ServerConfig{
				TrustedProxies:           []string{"127.0.0.1"},
				TrustedProxiesConfigured: true,
			},
		}
		r := gin.New()
		require.NoError(t, r.SetTrustedProxies(cfg.Server.TrustedProxies))
		r.Use(servermiddleware.SessionBindingContext(cfg))
		var gotIP string
		r.GET("/ws", func(c *gin.Context) {
			gotIP = opsWSClientIP(c)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/ws", nil)
		req.RemoteAddr = "10.0.0.5:41234"
		req.Header.Add("X-Forwarded-For", "1.2.3.4, 192.0.2.5")
		req.Header.Add("X-Forwarded-For", "203.0.113.88, 10.0.0.9")
		r.ServeHTTP(httptest.NewRecorder(), req)
		require.Equal(t, "203.0.113.88", gotIP)

		// Direct untrusted peer still cannot spoof XFF.
		reqUntrusted := httptest.NewRequest(http.MethodGet, "/ws", nil)
		reqUntrusted.RemoteAddr = "198.51.100.44:41234"
		reqUntrusted.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.88")
		r.ServeHTTP(httptest.NewRecorder(), reqUntrusted)
		require.Equal(t, "198.51.100.44", gotIP)
	})
}

func TestOpsWSPerIPLimitCannotBeBypassedBySpoofingLeftmostXFF(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prevLimits := opsWSLimits
	opsWSLimits = opsWSRuntimeLimits{MaxConns: 100, MaxConnsPerIP: 1}
	t.Cleanup(func() {
		opsWSLimits = prevLimits
		qpsWSCache.Stop()
		cancelQPSWSIdleStop()
	})

	const realClientIP = "203.0.113.77"
	require.True(t, tryAcquireOpsWSIPSlot(realClientIP, opsWSLimits.MaxConnsPerIP))
	t.Cleanup(func() {
		releaseOpsWSIPSlot(realClientIP)
	})

	cfg := &config.Config{
		Ops: config.OpsConfig{Enabled: true},
		Server: config.ServerConfig{
			TrustedProxies:           []string{"127.0.0.1"},
			TrustedProxiesConfigured: true,
		},
	}
	opsSvc := service.NewOpsService(nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &OpsHandler{opsService: opsSvc}

	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(cfg.Server.TrustedProxies))
	r.Use(servermiddleware.SessionBindingContext(cfg))
	r.GET("/api/v1/admin/ops/ws/qps", h.QPSWSHandler)

	// Rotating the client-supplied left-most X-Forwarded-For values must still hit
	// the per-IP limit for realClientIP (203.0.113.77).
	for _, spoofedLeft := range []string{"1.1.1.1", "8.8.8.8", "192.0.2.99"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/ops/ws/qps", nil)
		req.RemoteAddr = "127.0.0.1:50000"
		req.Header.Set("X-Forwarded-For", spoofedLeft+", "+realClientIP)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, "spoofed left-most IP %s must not bypass per-IP WS limit", spoofedLeft)
		require.Contains(t, rec.Body.String(), "too many connections")
	}
}

func TestOpsWS_QPSWSHandler_OriginSubprotocolAndRealtimeDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("cross-origin and forged X-Forwarded-Host rejected with 403", func(t *testing.T) {
		cfg := &config.Config{Ops: config.OpsConfig{Enabled: true}}
		h := &OpsHandler{opsService: service.NewOpsService(nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)}
		r := gin.New()
		r.GET("/api/v1/admin/ops/ws/qps", h.QPSWSHandler)
		srv := httptest.NewServer(r)
		defer srv.Close()
		t.Cleanup(func() {
			qpsWSCache.Stop()
			cancelQPSWSIdleStop()
		})

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/admin/ops/ws/qps"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		hdr := http.Header{}
		hdr.Set("Origin", "https://evil.example")
		hdr.Set("X-Forwarded-Host", "evil.example")
		conn, resp, err := coderws.Dial(ctx, wsURL, &coderws.DialOptions{
			HTTPHeader:   hdr,
			Subprotocols: []string{"sub2api-admin", "jwt.secret-token"},
		})
		if conn != nil {
			_ = conn.CloseNow()
		}
		require.Error(t, err)
		require.NotNil(t, resp)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
	})

	t.Run("strict policy rejects missing Origin with 403", func(t *testing.T) {
		prev := opsWSProxyConfig
		opsWSProxyConfig = OpsWSProxyConfig{
			TrustProxy:   true,
			OriginPolicy: OriginPolicyStrict,
		}
		t.Cleanup(func() {
			opsWSProxyConfig = prev
			qpsWSCache.Stop()
			cancelQPSWSIdleStop()
		})

		cfg := &config.Config{Ops: config.OpsConfig{Enabled: true}}
		h := &OpsHandler{opsService: service.NewOpsService(nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)}
		r := gin.New()
		r.GET("/api/v1/admin/ops/ws/qps", h.QPSWSHandler)
		srv := httptest.NewServer(r)
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/admin/ops/ws/qps"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		conn, resp, err := coderws.Dial(ctx, wsURL, &coderws.DialOptions{
			Subprotocols: []string{"sub2api-admin"},
		})
		if conn != nil {
			_ = conn.CloseNow()
		}
		require.Error(t, err)
		require.NotNil(t, resp)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
	})

	t.Run("same-origin upgrade negotiates sub2api-admin without echoing jwt token", func(t *testing.T) {
		cfg := &config.Config{Ops: config.OpsConfig{Enabled: true}}
		h := &OpsHandler{opsService: service.NewOpsService(nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)}
		r := gin.New()
		r.GET("/api/v1/admin/ops/ws/qps", h.QPSWSHandler)
		srv := httptest.NewServer(r)
		defer srv.Close()
		t.Cleanup(func() {
			qpsWSCache.Stop()
			cancelQPSWSIdleStop()
		})

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/admin/ops/ws/qps"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		hdr := http.Header{}
		hdr.Set("Origin", srv.URL)
		conn, resp, err := coderws.Dial(ctx, wsURL, &coderws.DialOptions{
			HTTPHeader:   hdr,
			Subprotocols: []string{"sub2api-admin", "jwt.must-not-echo"},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.Equal(t, "sub2api-admin", resp.Header.Get("Sec-WebSocket-Protocol"))
		require.Equal(t, "sub2api-admin", conn.Subprotocol())
		require.NoError(t, conn.Close(coderws.StatusNormalClosure, "done"))
	})

	t.Run("realtime disabled upgrades and closes deterministically with 4001", func(t *testing.T) {
		cfg := &config.Config{Ops: config.OpsConfig{Enabled: false}}
		h := &OpsHandler{opsService: service.NewOpsService(nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)}
		r := gin.New()
		r.GET("/api/v1/admin/ops/ws/qps", h.QPSWSHandler)
		srv := httptest.NewServer(r)
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/admin/ops/ws/qps"
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		hdr := http.Header{}
		hdr.Set("Origin", srv.URL)
		conn, _, err := coderws.Dial(ctx, wsURL, &coderws.DialOptions{
			HTTPHeader:   hdr,
			Subprotocols: []string{"sub2api-admin"},
		})
		require.NoError(t, err)
		defer func() { _ = conn.CloseNow() }()

		_, _, readErr := conn.Read(ctx)
		require.Error(t, readErr)
		require.Equal(t, opsWSCloseRealtimeDisabled, coderws.CloseStatus(readErr))
	})
}

func TestOpsWS_HandleQPSWebSocket_PushPingAndGracefulShutdown(t *testing.T) {
	prevPayload := qpsWSCache.getPayload()
	qpsWSCache.payload.Store([]byte(`{"type":"qps_update","data":{"qps":12.5}}`))
	t.Cleanup(func() {
		if prevPayload != nil {
			qpsWSCache.payload.Store(prevPayload)
		} else {
			qpsWSCache.payload.Store([]byte(nil))
		}
	})

	serverCtx, serverCancel := context.WithCancel(context.Background())
	defer serverCancel()
	handlerDone := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			t.Errorf("accept failed: %v", err)
			return
		}
		defer func() {
			_ = conn.CloseNow()
			close(handlerDone)
		}()
		handleQPSWebSocketWithIntervals(serverCtx, conn, 15*time.Millisecond, 25*time.Millisecond, 500*time.Millisecond, time.Second)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer dialCancel()

	var pingReceived atomic.Int32
	clientConn, _, err := coderws.Dial(dialCtx, wsURL, &coderws.DialOptions{
		OnPingReceived: func(_ context.Context, _ []byte) bool {
			pingReceived.Add(1)
			return true
		},
	})
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	// Read a couple of pushed QPS payloads while allowing at least one heartbeat Ping/Pong round-trip.
	for i := 0; i < 3; i++ {
		msgType, data, readErr := clientConn.Read(dialCtx)
		require.NoError(t, readErr)
		require.Equal(t, coderws.MessageText, msgType)
		require.Contains(t, string(data), `"qps_update"`)
	}
	require.GreaterOrEqual(t, pingReceived.Load(), int32(1), "expected heartbeat ping frame from server")

	// Trigger graceful server shutdown and confirm client receives clean StatusNormalClosure.
	serverCancel()
	for {
		_, _, readErr := clientConn.Read(dialCtx)
		if readErr != nil {
			require.Equal(t, coderws.StatusNormalClosure, coderws.CloseStatus(readErr))
			break
		}
	}

	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleQPSWebSocket did not exit promptly after context cancel")
	}
}

func TestOpsWS_IdleStopTimerRaceCannotFreezeActiveClient(t *testing.T) {
	// Wait for any hijacked handler from a prior test to finish releasing its slot
	// before mutating shared QPS WS idle-stop state.
	require.Eventually(t, func() bool {
		return wsConnCount.Load() == 0
	}, time.Second, 5*time.Millisecond, "prior test WS connections must drain before starting idle-stop race test")

	qpsWSIdleStopMu.Lock()
	prevDelay := qpsWSIdleStopDelay
	qpsWSIdleStopDelay = 12 * time.Millisecond
	qpsWSIdleStopMu.Unlock()
	t.Cleanup(func() {
		cancelQPSWSIdleStop()
		qpsWSCache.Stop()
		qpsWSIdleStopMu.Lock()
		qpsWSIdleStopDelay = prevDelay
		qpsWSIdleStopMu.Unlock()
		wsConnCount.Store(0)
	})

	cancelQPSWSIdleStop()
	qpsWSCache.Stop()

	cfg := &config.Config{Ops: config.OpsConfig{Enabled: true}}
	opsSvc := service.NewOpsService(nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)

	// Stress concurrent connect (tryAcquireOpsWSTotalSlot -> startQPSWSCache)
	// against disconnect (wsConnCount.Add(-1) == 0 -> scheduleQPSWSIdleStop) right
	// across the idle-stop timer boundary.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if tryAcquireOpsWSTotalSlot(100) {
					startQPSWSCache(opsSvc)
					time.Sleep(time.Millisecond)
					if wsConnCount.Add(-1) == 0 {
						scheduleQPSWSIdleStop()
					}
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()

	// Now connect one active client right around when any pending idle timer may fire.
	require.True(t, tryAcquireOpsWSTotalSlot(100))
	startQPSWSCache(opsSvc)

	// Wait well past qpsWSIdleStopDelay: cache MUST stay running while client is connected.
	time.Sleep(50 * time.Millisecond)
	qpsWSCache.mu.Lock()
	runningWhileActive := qpsWSCache.running
	qpsWSCache.mu.Unlock()
	require.True(t, runningWhileActive, "active WS client must never have qpsWSCache stopped by a racing idle timer")

	// Disconnect last client -> after idle delay, cache MUST stop cleanly.
	require.Equal(t, int32(0), wsConnCount.Add(-1))
	scheduleQPSWSIdleStop()

	require.Eventually(t, func() bool {
		qpsWSCache.mu.Lock()
		defer qpsWSCache.mu.Unlock()
		return !qpsWSCache.running
	}, time.Second, 5*time.Millisecond, "qpsWSCache should stop once idle delay elapses with 0 active clients")
}
