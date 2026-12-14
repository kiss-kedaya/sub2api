package admin

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
)

type OpsWSProxyConfig struct {
	TrustProxy             bool
	TrustedProxies         []netip.Prefix
	TrustedProxiesExplicit bool
	OriginPolicy           string
}

const (
	envOpsWSTrustProxy     = "OPS_WS_TRUST_PROXY"
	envOpsWSTrustedProxies = "OPS_WS_TRUSTED_PROXIES"
	envOpsWSOriginPolicy   = "OPS_WS_ORIGIN_POLICY"
	envOpsWSMaxConns       = "OPS_WS_MAX_CONNS"
	envOpsWSMaxConnsPerIP  = "OPS_WS_MAX_CONNS_PER_IP"
)

const (
	OriginPolicyStrict     = "strict"
	OriginPolicyPermissive = "permissive"
)

var opsWSProxyConfig = loadOpsWSProxyConfigFromEnv()

var errOpsWSOriginNotAllowed = errors.New("websocket origin not allowed")

func acceptOpsWS(c *gin.Context) (*coderws.Conn, error) {
	if c == nil || c.Request == nil {
		return nil, errOpsWSOriginNotAllowed
	}
	if !isAllowedOpsWSOrigin(c.Request) {
		http.Error(c.Writer, "websocket: request origin not allowed", http.StatusForbidden)
		return nil, errOpsWSOriginNotAllowed
	}
	if timingHeaders := servermiddleware.ServerTimingResponseHeader(c); timingHeaders != nil {
		for k, vals := range timingHeaders {
			c.Writer.Header().Del(k)
			for _, v := range vals {
				c.Writer.Header().Add(k, v)
			}
		}
	}
	return coderws.Accept(c.Writer, c.Request, &coderws.AcceptOptions{
		// Subprotocol negotiation:
		// - The frontend passes ["sub2api-admin", "jwt.<token>"].
		// - We always select "sub2api-admin" so the token is never echoed back in the handshake response.
		Subprotocols: []string{"sub2api-admin"},
		// Origin is strictly validated above by isAllowedOpsWSOrigin against r.Host
		// (never trusting Referer or X-Forwarded-Host, while allowing same-host non-default ports
		// and configurable permissive/strict empty-Origin policy).
		InsecureSkipVerify: true,
		CompressionMode:    coderws.CompressionNoContextTakeover,
	})
}

const (
	qpsWSPushInterval       = 2 * time.Second
	qpsWSRefreshInterval    = 5 * time.Second
	qpsWSRequestCountWindow = 1 * time.Minute

	defaultMaxWSConns      = 100
	defaultMaxWSConnsPerIP = 20
)

var wsConnCount atomic.Int32
var wsConnCountByIPMu sync.Mutex
var wsConnCountByIP = make(map[string]int32)

var qpsWSIdleStopDelay = 30 * time.Second

const (
	opsWSCloseRealtimeDisabled coderws.StatusCode = 4001
)

var qpsWSIdleStopMu sync.Mutex
var qpsWSIdleStopTimer *time.Timer

func cancelQPSWSIdleStop() {
	qpsWSIdleStopMu.Lock()
	if qpsWSIdleStopTimer != nil {
		qpsWSIdleStopTimer.Stop()
		qpsWSIdleStopTimer = nil
	}
	qpsWSIdleStopMu.Unlock()
}

func startQPSWSCache(opsService *service.OpsService) {
	qpsWSIdleStopMu.Lock()
	defer qpsWSIdleStopMu.Unlock()
	if qpsWSIdleStopTimer != nil {
		qpsWSIdleStopTimer.Stop()
		qpsWSIdleStopTimer = nil
	}
	qpsWSCache.start(opsService)
}

func scheduleQPSWSIdleStop() {
	qpsWSIdleStopMu.Lock()
	defer qpsWSIdleStopMu.Unlock()
	if qpsWSIdleStopTimer != nil || wsConnCount.Load() != 0 {
		return
	}
	var self *time.Timer
	self = time.AfterFunc(qpsWSIdleStopDelay, func() {
		qpsWSIdleStopMu.Lock()
		defer qpsWSIdleStopMu.Unlock()
		if qpsWSIdleStopTimer != self {
			return
		}
		qpsWSIdleStopTimer = nil
		// Only stop if truly idle at fire time.
		if wsConnCount.Load() == 0 {
			qpsWSCache.Stop()
		}
	})
	qpsWSIdleStopTimer = self
}

type opsWSRuntimeLimits struct {
	MaxConns      int32
	MaxConnsPerIP int32
}

var opsWSLimits = loadOpsWSRuntimeLimitsFromEnv()

const (
	qpsWSWriteTimeout = 10 * time.Second
	qpsWSPongWait     = 60 * time.Second
	qpsWSPingInterval = 30 * time.Second

	// We don't expect clients to send application messages; we only read to process control frames (Pong/Close).
	qpsWSMaxReadBytes = 1024
)

type opsWSQPSCache struct {
	refreshInterval    time.Duration
	requestCountWindow time.Duration

	lastUpdatedUnixNano atomic.Int64
	payload             atomic.Value // []byte

	opsService *service.OpsService
	cancel     context.CancelFunc
	done       chan struct{}

	mu      sync.Mutex
	running bool
}

var qpsWSCache = &opsWSQPSCache{
	refreshInterval:    qpsWSRefreshInterval,
	requestCountWindow: qpsWSRequestCountWindow,
}

func (c *opsWSQPSCache) start(opsService *service.OpsService) {
	if c == nil || opsService == nil {
		return
	}

	for {
		c.mu.Lock()
		if c.running {
			c.mu.Unlock()
			return
		}

		// If a previous refresh loop is currently stopping, wait for it to fully exit.
		done := c.done
		if done != nil {
			c.mu.Unlock()
			<-done

			c.mu.Lock()
			if c.done == done && !c.running {
				c.done = nil
			}
			c.mu.Unlock()
			continue
		}

		c.opsService = opsService
		ctx, cancel := context.WithCancel(context.Background())
		c.cancel = cancel
		c.done = make(chan struct{})
		done = c.done
		c.running = true
		c.mu.Unlock()

		go func() {
			defer close(done)
			c.refreshLoop(ctx)
		}()
		return
	}
}

// Stop stops the background refresh loop.
// It is safe to call multiple times.
func (c *opsWSQPSCache) Stop() {
	if c == nil {
		return
	}

	c.mu.Lock()
	if !c.running {
		done := c.done
		c.mu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	cancel := c.cancel
	c.cancel = nil
	c.running = false
	c.opsService = nil
	done := c.done
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}

	c.mu.Lock()
	if c.done == done && !c.running {
		c.done = nil
	}
	c.mu.Unlock()
}

func (c *opsWSQPSCache) refreshLoop(ctx context.Context) {
	ticker := time.NewTicker(c.refreshInterval)
	defer ticker.Stop()

	c.refresh(ctx)
	for {
		select {
		case <-ticker.C:
			c.refresh(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func (c *opsWSQPSCache) refresh(parentCtx context.Context) {
	if c == nil {
		return
	}

	c.mu.Lock()
	opsService := c.opsService
	c.mu.Unlock()
	if opsService == nil {
		return
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()

	now := time.Now().UTC()
	stats, err := opsService.GetWindowStats(ctx, now.Add(-c.requestCountWindow), now)
	if err != nil || stats == nil {
		if err != nil {
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] refresh: get window stats failed: %v", err)
		}
		return
	}

	requestCount := stats.SuccessCount + stats.ErrorCountTotal
	qps := 0.0
	tps := 0.0
	if c.requestCountWindow > 0 {
		seconds := c.requestCountWindow.Seconds()
		qps = roundTo1DP(float64(requestCount) / seconds)
		tps = roundTo1DP(float64(stats.TokenConsumed) / seconds)
	}

	payload := gin.H{
		"type":      "qps_update",
		"timestamp": now.Format(time.RFC3339),
		"data": gin.H{
			"qps":           qps,
			"tps":           tps,
			"request_count": requestCount,
		},
	}

	msg, err := json.Marshal(payload)
	if err != nil {
		logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] refresh: marshal payload failed: %v", err)
		return
	}

	c.payload.Store(msg)
	c.lastUpdatedUnixNano.Store(now.UnixNano())
}

func roundTo1DP(v float64) float64 {
	return math.Round(v*10) / 10
}

func (c *opsWSQPSCache) getPayload() []byte {
	if c == nil {
		return nil
	}
	if cached, ok := c.payload.Load().([]byte); ok && cached != nil {
		return cached
	}
	return nil
}

func closeWS(conn *coderws.Conn, code coderws.StatusCode, reason string) {
	if conn == nil {
		return
	}
	_ = conn.Close(code, reason)
	_ = conn.CloseNow()
}

// QPSWSHandler handles realtime QPS push via WebSocket.
// GET /api/v1/admin/ops/ws/qps
func (h *OpsHandler) QPSWSHandler(c *gin.Context) {
	clientIP := opsWSClientIP(c)

	if h == nil || h.opsService == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ops service not initialized"})
		return
	}

	// If realtime monitoring is disabled, prefer a successful WS upgrade followed by a clean close
	// with a deterministic close code. This prevents clients from spinning on 404/1006 reconnect loops.
	if !h.opsService.IsRealtimeMonitoringEnabled(c.Request.Context()) {
		conn, err := acceptOpsWS(c)
		if err != nil {
			if !c.Writer.Written() {
				c.JSON(http.StatusNotFound, gin.H{"error": "ops realtime monitoring is disabled"})
			}
			return
		}
		closeWS(conn, opsWSCloseRealtimeDisabled, "realtime_disabled")
		return
	}

	// Reserve a global slot before cancelling idle stop or starting the cache so
	// wsConnCount > 0 is visible to any concurrent idle-stop callback.
	if !tryAcquireOpsWSTotalSlot(opsWSLimits.MaxConns) {
		logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] connection limit reached: %d/%d", wsConnCount.Load(), opsWSLimits.MaxConns)
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "too many connections"})
		return
	}
	defer func() {
		if wsConnCount.Add(-1) == 0 {
			scheduleQPSWSIdleStop()
		}
	}()

	// Lazily start the background refresh loop under qpsWSIdleStopMu so unit tests
	// that never hit the websocket route don't spawn goroutines and an idle-stop
	// timer callback cannot race with start().
	startQPSWSCache(h.opsService)

	if opsWSLimits.MaxConnsPerIP > 0 && clientIP != "" {
		if !tryAcquireOpsWSIPSlot(clientIP, opsWSLimits.MaxConnsPerIP) {
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] per-ip connection limit reached: ip=%s limit=%d", clientIP, opsWSLimits.MaxConnsPerIP)
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "too many connections"})
			return
		}
		defer releaseOpsWSIPSlot(clientIP)
	}

	conn, err := acceptOpsWS(c)
	if err != nil {
		logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] upgrade failed: %v", err)
		return
	}

	defer func() {
		_ = conn.CloseNow()
	}()

	handleQPSWebSocket(c.Request.Context(), conn)
}

func tryAcquireOpsWSTotalSlot(limit int32) bool {
	if limit <= 0 {
		return true
	}
	for {
		current := wsConnCount.Load()
		if current >= limit {
			return false
		}
		if wsConnCount.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func tryAcquireOpsWSIPSlot(clientIP string, limit int32) bool {
	if strings.TrimSpace(clientIP) == "" || limit <= 0 {
		return true
	}
	wsConnCountByIPMu.Lock()
	defer wsConnCountByIPMu.Unlock()
	current := wsConnCountByIP[clientIP]
	if current >= limit {
		return false
	}
	wsConnCountByIP[clientIP] = current + 1
	return true
}

func releaseOpsWSIPSlot(clientIP string) {
	if strings.TrimSpace(clientIP) == "" {
		return
	}
	wsConnCountByIPMu.Lock()
	defer wsConnCountByIPMu.Unlock()
	current, ok := wsConnCountByIP[clientIP]
	if !ok {
		return
	}
	if current <= 1 {
		delete(wsConnCountByIP, clientIP)
		return
	}
	wsConnCountByIP[clientIP] = current - 1
}

func isExpectedOpsWSCloseError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return true
	}
	status := coderws.CloseStatus(err)
	return status == coderws.StatusNormalClosure ||
		status == coderws.StatusGoingAway ||
		status == coderws.StatusNoStatusRcvd
}

func handleQPSWebSocket(parentCtx context.Context, conn *coderws.Conn) {
	handleQPSWebSocketWithIntervals(parentCtx, conn, qpsWSPushInterval, qpsWSPingInterval, qpsWSPongWait, qpsWSWriteTimeout)
}

func handleQPSWebSocketWithIntervals(
	parentCtx context.Context,
	conn *coderws.Conn,
	pushInterval time.Duration,
	pingInterval time.Duration,
	pongWait time.Duration,
	writeTimeout time.Duration,
) {
	if conn == nil {
		return
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	readCtx, readCancel := context.WithCancel(context.Background())
	defer readCancel()

	var closing atomic.Bool
	var closeOnce sync.Once
	closeConnNow := func() {
		closeOnce.Do(func() {
			closing.Store(true)
			readCancel()
			_ = conn.CloseNow()
		})
	}
	closeConnGraceful := func() {
		closeOnce.Do(func() {
			closing.Store(true)
			_ = conn.Close(coderws.StatusNormalClosure, "")
			readCancel()
			_ = conn.CloseNow()
		})
	}

	var forceImmediateClose atomic.Bool
	var wg sync.WaitGroup

	// Reader goroutine: enforces read limit and pumps control frames (Pong/Close)
	// required by coder/websocket for Ping and graceful close handling.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()

		conn.SetReadLimit(qpsWSMaxReadBytes)
		for {
			_, _, err := conn.Read(readCtx)
			if err != nil {
				if coderws.CloseStatus(err) != -1 {
					forceImmediateClose.Store(true)
				}
				if !closing.Load() && readCtx.Err() == nil && !isExpectedOpsWSCloseError(err) {
					logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] read failed: %v", err)
				}
				return
			}
		}
	}()

	// Heartbeat goroutine: sends Ping every pingInterval and waits up to pongWait
	// for Pong without blocking periodic QPS payload pushes.
	// Ping uses readCtx (not ctx) so server-initiated ctx cancellation can send a
	// clean 1000 Close frame without an in-flight Ping context cancellation aborting
	// the underlying TCP connection first.
	wg.Add(1)
	go func() {
		defer wg.Done()

		pingTicker := time.NewTicker(pingInterval)
		defer pingTicker.Stop()

		for {
			select {
			case <-pingTicker.C:
				pingCtx, pingCancel := context.WithTimeout(readCtx, pongWait)
				err := conn.Ping(pingCtx)
				pingCancel()
				if err != nil {
					if !closing.Load() && ctx.Err() == nil {
						logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] ping failed: %v", err)
						forceImmediateClose.Store(true)
						cancel()
					}
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	// Push QPS data every 2 seconds (values are globally cached and refreshed at most once per qpsWSRefreshInterval).
	pushTicker := time.NewTicker(pushInterval)
	defer pushTicker.Stop()

	for {
		select {
		case <-pushTicker.C:
			msg := qpsWSCache.getPayload()
			if msg == nil {
				continue
			}
			// Use a detached timeout so outer ctx cancellation does not abort an
			// in-flight coder/websocket Write and drop the subsequent Close frame.
			writeCtx, writeCancel := context.WithTimeout(context.Background(), writeTimeout)
			err := conn.Write(writeCtx, coderws.MessageText, msg)
			writeCancel()
			if err != nil {
				if !closing.Load() && ctx.Err() == nil {
					logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] write failed: %v", err)
				}
				cancel()
				closeConnNow()
				wg.Wait()
				return
			}

		case <-ctx.Done():
			if forceImmediateClose.Load() {
				closeConnNow()
			} else {
				closeConnGraceful()
			}
			wg.Wait()
			return
		}
	}
}

func isAllowedOpsWSOrigin(r *http.Request) bool {
	if r == nil {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		switch strings.ToLower(strings.TrimSpace(opsWSProxyConfig.OriginPolicy)) {
		case OriginPolicyStrict:
			return false
		case OriginPolicyPermissive, "":
			return true
		default:
			return true
		}
	}
	parsed, err := url.Parse(origin)
	if err != nil || !parsed.IsAbs() || parsed.Opaque != "" || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if scheme != "http" && scheme != "https" {
		return false
	}
	validOriginHost, ok := ip.ValidateRequestHost(parsed.Host)
	if !ok {
		return false
	}
	originHost := strings.ToLower(hostWithoutPort(validOriginHost))
	if originHost == "" {
		return false
	}

	// Match Origin strictly against the request's validated Host header.
	// Do not read X-Forwarded-Host here: reverse proxies commonly pass
	// client-supplied X-Forwarded-Host values through to loopback upstreams.
	validReqHost, ok := ip.ValidateRequestHost(r.Host)
	if !ok {
		return false
	}
	reqHost := strings.ToLower(hostWithoutPort(validReqHost))
	if reqHost == "" {
		return false
	}
	return originHost == reqHost
}

// opsWSClientIP resolves the authoritative client IP for WebSocket per-IP
// connection limiting. By default it delegates to middleware.SecurityClientIP,
// which enforces server.trusted_proxies and walks X-Forwarded-For right-to-left.
// When OPS_WS_TRUST_PROXY=false is set, forwarded headers are ignored and the
// direct TCP peer IP is returned. When OPS_WS_TRUSTED_PROXIES is explicitly
// configured and matches the TCP peer, X-Forwarded-For is walked right-to-left
// skipping those trusted proxies so client-spoofed left-most hops are ignored.
func opsWSClientIP(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if !opsWSProxyConfig.TrustProxy {
		return opsWSPeerIP(c)
	}
	if opsWSProxyConfig.TrustedProxiesExplicit {
		if peerIP := opsWSPeerIP(c); peerIP != "" {
			if peerAddr, err := netip.ParseAddr(peerIP); err == nil &&
				isAddrInTrustedProxies(peerAddr.Unmap(), opsWSProxyConfig.TrustedProxies) {
				var xffRaw string
				if c.Request != nil {
					xffRaw = strings.Join(c.Request.Header.Values("X-Forwarded-For"), ",")
				}
				if resolved := rightmostUntrustedXFF(xffRaw, opsWSProxyConfig.TrustedProxies); resolved != "" {
					return resolved
				}
				if xRealIP := parseOpsWSIP(c.GetHeader("X-Real-IP")); xRealIP != "" {
					return xRealIP
				}
				return peerIP
			}
		}
	}
	return servermiddleware.SecurityClientIP(c)
}

func opsWSPeerIP(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	remoteAddr := strings.TrimSpace(c.Request.RemoteAddr)
	if remoteAddr == "" {
		return ""
	}
	host := remoteAddr
	if parsedHost, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = parsedHost
	}
	return parseOpsWSIP(host)
}

func parseOpsWSIP(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	raw = strings.Trim(raw, "[]")
	addr, err := netip.ParseAddr(raw)
	if err != nil || !addr.IsValid() {
		return ""
	}
	return addr.Unmap().String()
}

func rightmostUntrustedXFF(raw string, trusted []netip.Prefix) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		candidate := parseOpsWSIP(parts[i])
		if candidate == "" {
			continue
		}
		addr, err := netip.ParseAddr(candidate)
		if err != nil || !addr.IsValid() {
			continue
		}
		if isAddrInTrustedProxies(addr.Unmap(), trusted) {
			continue
		}
		return addr.Unmap().String()
	}
	return ""
}

func isAddrInTrustedProxies(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() {
		return false
	}
	for _, p := range trusted {
		if p.Bits() == 0 {
			continue
		}
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func loadOpsWSProxyConfigFromEnv() OpsWSProxyConfig {
	cfg := OpsWSProxyConfig{
		TrustProxy:     true,
		TrustedProxies: defaultTrustedProxies(),
		OriginPolicy:   OriginPolicyPermissive,
	}

	if v := strings.TrimSpace(os.Getenv(envOpsWSTrustProxy)); v != "" {
		if parsed, err := strconv.ParseBool(v); err == nil {
			cfg.TrustProxy = parsed
		} else {
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] invalid %s=%q (expected bool); using default=%v", envOpsWSTrustProxy, v, cfg.TrustProxy)
		}
	}

	if raw := strings.TrimSpace(os.Getenv(envOpsWSTrustedProxies)); raw != "" {
		prefixes, invalid := parseTrustedProxyList(raw)
		if len(invalid) > 0 {
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] invalid %s entries ignored: %s", envOpsWSTrustedProxies, strings.Join(invalid, ", "))
		}
		cfg.TrustedProxies = prefixes
		cfg.TrustedProxiesExplicit = true
	}

	if v := strings.TrimSpace(os.Getenv(envOpsWSOriginPolicy)); v != "" {
		normalized := strings.ToLower(v)
		switch normalized {
		case OriginPolicyStrict, OriginPolicyPermissive:
			cfg.OriginPolicy = normalized
		default:
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] invalid %s=%q (expected %q or %q); using default=%q", envOpsWSOriginPolicy, v, OriginPolicyStrict, OriginPolicyPermissive, cfg.OriginPolicy)
		}
	}

	return cfg
}

func loadOpsWSRuntimeLimitsFromEnv() opsWSRuntimeLimits {
	cfg := opsWSRuntimeLimits{
		MaxConns:      defaultMaxWSConns,
		MaxConnsPerIP: defaultMaxWSConnsPerIP,
	}

	if v := strings.TrimSpace(os.Getenv(envOpsWSMaxConns)); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			cfg.MaxConns = int32(parsed)
		} else {
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] invalid %s=%q (expected int>0); using default=%d", envOpsWSMaxConns, v, cfg.MaxConns)
		}
	}
	if v := strings.TrimSpace(os.Getenv(envOpsWSMaxConnsPerIP)); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed >= 0 {
			cfg.MaxConnsPerIP = int32(parsed)
		} else {
			logger.LegacyPrintf("handler.admin.ops_ws", "[OpsWS] invalid %s=%q (expected int>=0); using default=%d", envOpsWSMaxConnsPerIP, v, cfg.MaxConnsPerIP)
		}
	}
	return cfg
}

func defaultTrustedProxies() []netip.Prefix {
	prefixes, _ := parseTrustedProxyList("127.0.0.0/8,::1/128")
	return prefixes
}

func parseTrustedProxyList(raw string) (prefixes []netip.Prefix, invalid []string) {
	for _, token := range strings.Split(raw, ",") {
		item := strings.TrimSpace(token)
		if item == "" {
			continue
		}

		var (
			p   netip.Prefix
			err error
		)
		if strings.Contains(item, "/") {
			p, err = netip.ParsePrefix(item)
		} else {
			var addr netip.Addr
			addr, err = netip.ParseAddr(item)
			if err == nil {
				addr = addr.Unmap()
				bits := 128
				if addr.Is4() {
					bits = 32
				}
				p = netip.PrefixFrom(addr, bits)
			}
		}

		if err != nil || !p.IsValid() || p.Bits() == 0 {
			invalid = append(invalid, item)
			continue
		}
		if p.Addr().Is4In6() {
			bits := p.Bits() - 96
			if bits <= 0 {
				invalid = append(invalid, item)
				continue
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), bits)
		}

		prefixes = append(prefixes, p.Masked())
	}
	return prefixes, invalid
}

func hostWithoutPort(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	if strings.HasPrefix(hostport, "[") && strings.HasSuffix(hostport, "]") {
		return strings.Trim(hostport, "[]")
	}
	parts := strings.Split(hostport, ":")
	return parts[0]
}
