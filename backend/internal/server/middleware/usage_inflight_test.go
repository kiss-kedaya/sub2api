package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func TestTrackUsageInflightSkipsRedisForFastRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	service.SetUsageInflightStore(repository.NewUsageInflightCache(rdb))
	t.Cleanup(func() {
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
		service.SetUsageInflightStore(nil)
	})

	router := gin.New()
	router.Use(ClientRequestID())
	router.GET("/v1/responses", func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: 8, User: &service.User{ID: 8, Email: "user@example.test"}})
		stop := trackUsageInflight(c)
		defer stop()
		_, _ = c.Writer.Write([]byte("hello world!!!!"))
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if n := len(server.Keys()); n != 0 {
		t.Fatalf("fast request touched redis keys: %v", server.Keys())
	}
}

func TestTrackUsageInflightRecordsFirstByteThenDeletes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	service.SetUsageInflightStore(repository.NewUsageInflightCache(rdb))
	t.Cleanup(func() {
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
		service.SetUsageInflightStore(nil)
	})

	seen := make(chan service.UsageInflightSnapshot, 1)
	router := gin.New()
	router.Use(ClientRequestID())
	router.GET("/v1/responses", func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: 8, Name: "test-key", User: &service.User{ID: 8, Email: "user@example.test"}})
		c.Set(string(ContextKeyUser), AuthSubject{UserID: 8})
		c.Set("_gateway_inbound_endpoint", "/v1/responses")
		c.Set("openai_actual_upstream_endpoint", "/v1/chat/completions")
		c.Request = c.Request.WithContext(service.WithRequestedReasoningEffort(c.Request.Context(), "high"))
		stop := trackUsageInflight(c)
		defer stop()
		c.Writer.WriteHeader(http.StatusOK)
		_, _ = c.Writer.Write([]byte("hello world!!!!"))
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			rows := service.VisibleUsageInflight(c.Request.Context(), 8, usagestats.UsageLogFilters{}, nil)
			if len(rows) == 1 && rows[0].FirstTokenMs != nil && rows[0].OutputTokens >= 1 {
				seen <- rows[0]
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	select {
	case row := <-seen:
		if row.Email != "user@example.test" || row.APIKeyName != "test-key" || row.InboundEndpoint != "/v1/responses" || row.UpstreamEndpoint != "/v1/chat/completions" || row.ReasoningEffort != "high" {
			t.Fatalf("row=%+v", row)
		}
	default:
		t.Fatal("inflight row was not visible during the request")
	}
	deadline := time.Now().Add(time.Second)
	for {
		left := service.VisibleUsageInflight(req.Context(), 8, usagestats.UsageLogFilters{}, nil)
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("should be gone, got %+v", left)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// headerSpyWriter 记下静默期内谁读了响应头。静默期里 handler 不碰 header，读的只能是别的 goroutine。
type headerSpyWriter struct {
	gin.ResponseWriter
	quiet atomic.Bool
	hits  atomic.Int32
}

func (w *headerSpyWriter) Header() http.Header {
	if w.quiet.Load() {
		w.hits.Add(1)
	}
	return w.ResponseWriter.Header()
}

// 线上 fatal error: concurrent map read and map write 的回归：
// 1 秒定时器不能去读 handler 还在写的响应头；SSE 标记改在首字节时由请求 goroutine 记下。
func TestTrackUsageInflightTimerLeavesResponseHeaderAlone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	service.SetUsageInflightStore(repository.NewUsageInflightCache(rdb))
	t.Cleanup(func() {
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
		service.SetUsageInflightStore(nil)
	})

	var spy *headerSpyWriter
	seen := make(chan service.UsageInflightSnapshot, 1)
	router := gin.New()
	router.Use(ClientRequestID())
	router.GET("/v1/responses", func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: 8, User: &service.User{ID: 8, Email: "user@example.test"}})
		spy = &headerSpyWriter{ResponseWriter: c.Writer}
		c.Writer = spy
		stop := trackUsageInflight(c)
		defer stop()
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.Write([]byte("hello world!!!!"))
		spy.quiet.Store(true)
		defer spy.quiet.Store(false)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if rows := service.VisibleUsageInflight(c.Request.Context(), 8, usagestats.UsageLogFilters{}, nil); len(rows) == 1 {
				seen <- rows[0]
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
	select {
	case row := <-seen:
		if !row.Stream {
			t.Fatalf("响应是 SSE，在途行应标 stream: %+v", row)
		}
	default:
		t.Fatal("inflight row was not visible during the request")
	}
	if n := spy.hits.Load(); n != 0 {
		t.Fatalf("定时器 goroutine 读了 %d 次响应头", n)
	}
}

// 线上死锁的回归。两种装心跳的时机，首个字节都必须是心跳，且请求必须正常结束：
//   - 早于 1 秒落库定时器：旧代码里落库刷新读被包装的响应头，会把心跳停掉；
//   - 晚于 1 秒落库定时器（先读大请求体或排队再装心跳）：首个心跳字节持着心跳锁，
//     在途记录首字节刷新又读被包装的响应头，要同一把锁，自己等自己，请求永远不返回。
func TestTrackUsageInflightHeartbeatFirstByte(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name         string
		installAfter time.Duration
		interval     time.Duration
		runFor       time.Duration
	}{
		{"before persist timer", 0, 1200 * time.Millisecond, 1500 * time.Millisecond},
		{"after persist timer", 1200 * time.Millisecond, 300 * time.Millisecond, 700 * time.Millisecond},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			service.SetUsageInflightStore(repository.NewUsageInflightCache(rdb))
			t.Cleanup(func() {
				waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
				service.SetUsageInflightStore(nil)
			})

			router := gin.New()
			router.Use(ClientRequestID())
			router.GET("/v1/responses", func(c *gin.Context) {
				c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: 8, User: &service.User{ID: 8, Email: "user@example.test"}})
				stop := trackUsageInflight(c)
				defer stop()
				time.Sleep(tc.installAfter)
				stopHeartbeat := service.StartOpenAIStreamSSEKeepalive(c, tc.interval)
				time.Sleep(tc.runFor)
				stopHeartbeat()
				_, _ = c.Writer.Write([]byte("data: done\n\n"))
			})
			rec := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/responses", nil))
			}()
			select {
			case <-done:
			case <-time.After(6 * time.Second):
				t.Fatal("请求卡死：心跳首字节触发的快照刷新和心跳锁互相等待")
			}
			if got := rec.Body.String(); !strings.HasPrefix(got, ": keepalive") {
				t.Fatalf("首个字节应是心跳，实际 %q", got)
			}
		})
	}
}

// A handler may replace Request while the timer refreshes account and model metadata.
func TestUsageInflightSnapshotUsesPublishedContext(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	initial := c.Request.Context()
	state := &usageInflightWriteState{ginCtx: c, requestCtx: initial}
	ctx := context.WithValue(initial, ctxkey.Model, "test-model")
	ctx = context.WithValue(ctx, ctxkey.AccountID, int64(42))
	ctx = service.WithRequestedReasoningEffort(ctx, "high")
	c.Set(service.UsageInflightRequestContextKey, ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			c.Request = c.Request.WithContext(context.WithValue(initial, ctxkey.Model, "other"))
		}
	}()
	for i := 0; i < 1000; i++ {
		state.mu.Lock()
		snap := state.snapshotLocked()
		state.mu.Unlock()
		if snap.Model != "test-model" || snap.AccountID != 42 || snap.ReasoningEffort != "high" {
			t.Fatalf("published metadata lost: %+v", snap)
		}
	}
	<-done
}

func TestTrackUsageInflightCancellationStopsRefresh(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.ClientRequestID, "test-request"))
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil).WithContext(ctx)
	c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: 8})
	stop := trackUsageInflight(c)
	defer stop()
	writer, ok := c.Writer.(*usageInflightWriter)
	if !ok {
		t.Fatal("tracker writer missing")
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for !writer.state.closedFlag.Load() {
		if time.Now().After(deadline) {
			t.Fatal("cancelled request left the refresh worker running")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUsageInflightSnapshotFollowsSelectedAccountAndGroup(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/messages", nil)
	state := &usageInflightWriteState{ginCtx: c, requestCtx: c.Request.Context()}
	for _, selected := range []struct {
		accountID, groupID     int64
		accountName, groupName string
	}{
		{11, 21, "first-account", "first-group"},
		{12, 22, "fallback-account", "fallback-group"},
		{13, 23, "", ""},
	} {
		ctx := context.WithValue(c.Request.Context(), ctxkey.Group, &service.Group{ID: selected.groupID, Name: selected.groupName})
		ctx = context.WithValue(ctx, ctxkey.AccountID, selected.accountID)
		ctx = context.WithValue(ctx, ctxkey.AccountName, selected.accountName)
		c.Set(service.UsageInflightRequestContextKey, ctx)
		state.mu.Lock()
		snap := state.snapshotLocked()
		state.mu.Unlock()
		if snap.AccountID != selected.accountID || snap.AccountName != selected.accountName || snap.GroupID != selected.groupID || snap.GroupName != selected.groupName {
			t.Fatalf("selected routing identity stale: %+v", snap)
		}
	}
}

// 网关自己的 SSE 心跳不是上游的输出：只有心跳的请求没有首字、输出为 0；
// 之后的真实内容才开始计首字和字节。线上曾把上游零回应的请求显示成「首字 10 秒、0.3 t/s」。
func TestUsageInflightIgnoresHeartbeatPadding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	state := &usageInflightWriteState{ginCtx: c, requestCtx: c.Request.Context()}
	state.snap.StartedAt = time.Now().Add(-30 * time.Second)
	writer := &usageInflightWriter{ResponseWriter: c.Writer, state: state}
	snapshot := func() service.UsageInflightSnapshot {
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.snapshotLocked()
	}

	for i := 0; i < 3; i++ {
		if _, err := writer.Write([]byte(": keepalive\n\n")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := writer.WriteString(": keepalive\n\n"); err != nil {
		t.Fatal(err)
	}
	if snap := snapshot(); snap.FirstTokenMs != nil || snap.OutputTokens != 0 || !snap.Stream {
		t.Fatalf("心跳被算成了输出: first=%v output=%d stream=%v", snap.FirstTokenMs, snap.OutputTokens, snap.Stream)
	}

	event := []byte("data: {\"delta\":\"hello world\"}\n\n")
	if _, err := writer.Write(event); err != nil {
		t.Fatal(err)
	}
	snap := snapshot()
	if snap.FirstTokenMs == nil || *snap.FirstTokenMs < 29000 {
		t.Fatalf("首字应记在第一段真实内容上: %v", snap.FirstTokenMs)
	}
	if snap.OutputTokens != len(event)/4 {
		t.Fatalf("输出只应统计真实内容: got %d want %d", snap.OutputTokens, len(event)/4)
	}
}

func TestIsSSEKeepaliveComment(t *testing.T) {
	for input, want := range map[string]bool{
		": keepalive\n\n":           true,
		":\n\n":                     true,
		": ping\n":                  true,
		": a\n: b\n\n":              true,
		": keepalive\r\n\r\n":       true,
		"":                          false,
		"data: {}\n\n":              false,
		"event: ping\ndata: {}\n\n": false,
		// A real event that happens to start with a comment line must still count.
		": p\ndata: {\"delta\":\"x\"}\n\n":   false,
		": p\n\ndata: x\n\n":                 false,
		"{\"error\":{}}":                     false,
		": no trailing newline":              false,
		":" + strings.Repeat("x", 80) + "\n": false,
	} {
		if got := isSSEKeepaliveComment(input); got != want {
			t.Errorf("isSSEKeepaliveComment(%q) = %v, want %v", input, got, want)
		}
		if got := isSSEKeepaliveComment([]byte(input)); got != want {
			t.Errorf("isSSEKeepaliveComment([]byte(%q)) = %v, want %v", input, got, want)
		}
	}
}

type spyUsageInflightBatchStore struct {
	mu          sync.Mutex
	rows        map[service.UsageInflightKey]service.UsageInflightSnapshot
	tombstones  map[service.UsageInflightKey]bool
	saveCalls   int
	deleteCalls []service.UsageInflightKey
	onSaveBatch func(snaps []service.UsageInflightSnapshot)
	onDelete    func(keys []service.UsageInflightKey)
}

func newSpyUsageInflightBatchStore() *spyUsageInflightBatchStore {
	return &spyUsageInflightBatchStore{
		rows:       make(map[service.UsageInflightKey]service.UsageInflightSnapshot),
		tombstones: make(map[service.UsageInflightKey]bool),
	}
}

func (s *spyUsageInflightBatchStore) Save(_ context.Context, snap service.UsageInflightSnapshot) error {
	return s.SaveBatch(context.Background(), []service.UsageInflightSnapshot{snap})
}

func (s *spyUsageInflightBatchStore) Delete(_ context.Context, userID int64, requestID string) error {
	return s.DeleteBatch(context.Background(), []service.UsageInflightKey{{UserID: userID, RequestID: requestID}})
}

func (s *spyUsageInflightBatchStore) ListUser(_ context.Context, userID int64) ([]service.UsageInflightSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []service.UsageInflightSnapshot
	for _, snap := range s.rows {
		if snap.UserID == userID {
			out = append(out, snap)
		}
	}
	return out, nil
}

func (s *spyUsageInflightBatchStore) ListAll(_ context.Context) ([]service.UsageInflightSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]service.UsageInflightSnapshot, 0, len(s.rows))
	for _, snap := range s.rows {
		out = append(out, snap)
	}
	return out, nil
}

func (s *spyUsageInflightBatchStore) SaveBatch(_ context.Context, snaps []service.UsageInflightSnapshot) error {
	s.mu.Lock()
	hook := s.onSaveBatch
	s.mu.Unlock()
	if hook != nil {
		hook(snaps)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveCalls++
	for _, snap := range snaps {
		k := service.UsageInflightKey{UserID: snap.UserID, RequestID: snap.RequestID}
		if s.tombstones[k] {
			continue
		}
		s.rows[k] = snap
	}
	return nil
}

func (s *spyUsageInflightBatchStore) DeleteBatch(_ context.Context, keys []service.UsageInflightKey) error {
	s.mu.Lock()
	for _, k := range keys {
		s.deleteCalls = append(s.deleteCalls, k)
		s.tombstones[k] = true
		delete(s.rows, k)
	}
	hook := s.onDelete
	s.mu.Unlock()
	if hook != nil {
		hook(keys)
	}
	return nil
}

type legacyOnlyUsageInflightStore struct {
	mu      sync.Mutex
	saved   []service.UsageInflightSnapshot
	deleted []service.UsageInflightKey
}

func (s *legacyOnlyUsageInflightStore) Save(_ context.Context, snap service.UsageInflightSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, snap)
	return nil
}

func (s *legacyOnlyUsageInflightStore) Delete(_ context.Context, userID int64, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, service.UsageInflightKey{UserID: userID, RequestID: requestID})
	return nil
}

func (s *legacyOnlyUsageInflightStore) ListUser(context.Context, int64) ([]service.UsageInflightSnapshot, error) {
	return nil, nil
}

func (s *legacyOnlyUsageInflightStore) ListAll(context.Context) ([]service.UsageInflightSnapshot, error) {
	return nil, nil
}

func waitForSweeperIdle(t *testing.T, sw interface{ isIdle() bool }, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if sw.isIdle() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("usage inflight sweeper did not exit cleanly after draining")
}

func TestTrackUsageInflightCancelAndStopDeletesOnceAndExitsSweeper(t *testing.T) {
	gin.SetMode(gin.TestMode)
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	spy := newSpyUsageInflightBatchStore()
	savedCh := make(chan struct{}, 1)
	spy.onSaveBatch = func(_ []service.UsageInflightSnapshot) {
		select {
		case savedCh <- struct{}{}:
		default:
		}
	}
	service.SetUsageInflightStore(spy)
	t.Cleanup(func() {
		service.SetUsageInflightStore(nil)
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.ClientRequestID, "req-single-delete"))
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)
	c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: 88})

	stop := trackUsageInflight(c)
	select {
	case <-savedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial persist")
	}

	// Simulate first byte arriving AFTER persist: note() must mark dirty and flush promptly without waiting 15s.
	firstByteSaved := make(chan struct{}, 1)
	spy.mu.Lock()
	spy.onSaveBatch = func(snaps []service.UsageInflightSnapshot) {
		for _, snap := range snaps {
			if snap.RequestID == "req-single-delete" && snap.FirstTokenMs != nil {
				select {
				case firstByteSaved <- struct{}{}:
				default:
				}
			}
		}
	}
	spy.mu.Unlock()
	if _, err := c.Writer.Write([]byte("hello world!!!!")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstByteSaved:
	case <-time.After(time.Second):
		t.Fatal("first byte after persist did not wake sweeper promptly")
	}

	// Cancel and stop: must trigger exactly ONE delete (no cancel+exit double delete).
	cancel()
	stop()
	stop()
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)

	spy.mu.Lock()
	deletes := append([]service.UsageInflightKey(nil), spy.deleteCalls...)
	spy.mu.Unlock()
	if len(deletes) != 1 || deletes[0] != (service.UsageInflightKey{UserID: 88, RequestID: "req-single-delete"}) {
		t.Fatalf("expected exactly one delete, got %+v", deletes)
	}
}

// 防幽灵行复活硬红线：SaveBatch 在途期间请求结束，即使写入落盘后，
// sweeper 逐条重检 state.closed 也必须补入删除队列并清理干净。
func TestTrackUsageInflightPostSaveClosedPreventsGhostRow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	// Intentionally disable tombstone blocking in this spy so ONLY a post-SaveBatch
	// follow-up DeleteBatch can erase a snapshot that landed after close().
	var (
		mu          sync.Mutex
		rows        = make(map[service.UsageInflightKey]service.UsageInflightSnapshot)
		deleteCount int
	)
	enteredSave := make(chan struct{}, 1)
	releaseSave := make(chan struct{})
	store := &ghostRowTestStore{
		saveFn: func(snaps []service.UsageInflightSnapshot) {
			select {
			case enteredSave <- struct{}{}:
			default:
			}
			<-releaseSave
			mu.Lock()
			for _, snap := range snaps {
				rows[service.UsageInflightKey{UserID: snap.UserID, RequestID: snap.RequestID}] = snap
			}
			mu.Unlock()
		},
		delFn: func(keys []service.UsageInflightKey) {
			mu.Lock()
			for _, k := range keys {
				delete(rows, k)
				deleteCount++
			}
			mu.Unlock()
		},
	}
	service.SetUsageInflightStore(store)
	t.Cleanup(func() {
		service.SetUsageInflightStore(nil)
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	reqCtx := context.WithValue(context.Background(), ctxkey.ClientRequestID, "req-ghost-check")
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)
	c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 5, UserID: 99})

	stop := trackUsageInflight(c)
	select {
	case <-enteredSave:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SaveBatch entry")
	}

	// Close the request WHILE SaveBatch is still in-flight (before it writes to store).
	stop()
	// Now let SaveBatch finish writing the stale snapshot into rows.
	close(releaseSave)

	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)

	mu.Lock()
	remaining := len(rows)
	dels := deleteCount
	mu.Unlock()
	if remaining != 0 {
		t.Fatalf("ghost row survived after SaveBatch + close race: remaining=%d deletes=%d", remaining, dels)
	}
	if dels == 0 {
		t.Fatal("expected follow-up DeleteBatch after post-save closed recheck")
	}
}

type ghostRowTestStore struct {
	saveFn func([]service.UsageInflightSnapshot)
	delFn  func([]service.UsageInflightKey)
}

func (s *ghostRowTestStore) Save(_ context.Context, snap service.UsageInflightSnapshot) error {
	s.saveFn([]service.UsageInflightSnapshot{snap})
	return nil
}
func (s *ghostRowTestStore) Delete(_ context.Context, userID int64, requestID string) error {
	s.delFn([]service.UsageInflightKey{{UserID: userID, RequestID: requestID}})
	return nil
}
func (s *ghostRowTestStore) ListUser(context.Context, int64) ([]service.UsageInflightSnapshot, error) {
	return nil, nil
}
func (s *ghostRowTestStore) ListAll(context.Context) ([]service.UsageInflightSnapshot, error) {
	return nil, nil
}
func (s *ghostRowTestStore) SaveBatch(_ context.Context, snaps []service.UsageInflightSnapshot) error {
	s.saveFn(snaps)
	return nil
}
func (s *ghostRowTestStore) DeleteBatch(_ context.Context, keys []service.UsageInflightKey) error {
	s.delFn(keys)
	return nil
}

// Gin Context 复用安全硬红线：真实 trackUsageInflight 的 close() 必须先持 state.mu 再置 closed=true; ginCtx=nil，
// 并发取消与 defer stop() 返回后立即覆写 gin.Context.Keys 不得与 sweeper.snapshotLocked() 产生数据竞态。
func TestTrackUsageInflightCloseHappensBeforeGinReuse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	spy := newSpyUsageInflightBatchStore()
	service.SetUsageInflightStore(spy)
	t.Cleanup(func() {
		service.SetUsageInflightStore(nil)
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	})

	const concurrency = 32
	var wg sync.WaitGroup
	wg.Add(concurrency)
	for i := 0; i < concurrency; i++ {
		go func(idx int) {
			defer wg.Done()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.ClientRequestID, fmt.Sprintf("req-reuse-%d", idx)))
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)
			c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: int64(100 + idx)})
			c.Set("_gateway_inbound_endpoint", "/v1/responses")

			stop := trackUsageInflight(c)
			// Stagger exits right across the 1s initial flush window so snapshotLocked() races with cancel()+stop().
			time.Sleep(time.Duration(990+(idx%25)) * time.Millisecond)

			var cancelWG sync.WaitGroup
			cancelWG.Add(1)
			go func() {
				defer cancelWG.Done()
				cancel()
			}()
			stop()
			// Simulate Gin engine immediately resetting & reusing c.Keys without locking after defer stop() returns.
			c.Keys = nil
			c.Keys = map[string]any{"_gateway_inbound_endpoint": "/reused"}
			cancelWG.Wait()
		}(i)
	}
	wg.Wait()
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
}

func TestTrackUsageInflightLegacyNonBatchStoreFallback(t *testing.T) {
	legacy := &legacyOnlyUsageInflightStore{}
	service.SetUsageInflightStore(legacy)
	t.Cleanup(func() { service.SetUsageInflightStore(nil) })

	snaps := []service.UsageInflightSnapshot{
		{UserID: 11, RequestID: "r1"},
		{UserID: 12, RequestID: "r2"},
		{UserID: 0, RequestID: "invalid"},
	}
	if err := service.SaveUsageInflightBatch(context.Background(), snaps); err != nil {
		t.Fatalf("SaveUsageInflightBatch fallback failed: %v", err)
	}
	keys := []service.UsageInflightKey{
		{UserID: 11, RequestID: "r1"},
		{UserID: 12, RequestID: "r2"},
		{UserID: 12, RequestID: "   "},
	}
	if err := service.DeleteUsageInflightBatch(context.Background(), keys); err != nil {
		t.Fatalf("DeleteUsageInflightBatch fallback failed: %v", err)
	}
	legacy.mu.Lock()
	defer legacy.mu.Unlock()
	if len(legacy.saved) != 2 || len(legacy.deleted) != 2 {
		t.Fatalf("unexpected fallback counts saved=%d deleted=%d", len(legacy.saved), len(legacy.deleted))
	}
}

func TestUsageInflightSweeperDeleteQueueBoundedAndDrains(t *testing.T) {
	sw := newUsageInflightSweeper()
	sw.mu.Lock()
	dropped := 0
	for i := 0; i < usageInflightDeleteQueueCap+50; i++ {
		if sw.enqueueDeleteLocked(service.UsageInflightKey{UserID: 1, RequestID: fmt.Sprintf("k-%d", i)}) {
			dropped++
		}
	}
	// Duplicate enqueue while pending must not drop or duplicate.
	if sw.enqueueDeleteLocked(service.UsageInflightKey{UserID: 1, RequestID: "k-0"}) {
		t.Fatal("duplicate pending key should not count as overflow drop")
	}
	pending := sw.pendingDeleteCountLocked()
	sw.mu.Unlock()

	if pending != usageInflightDeleteQueueCap {
		t.Fatalf("expected queue capped at %d, got %d", usageInflightDeleteQueueCap, pending)
	}
	if dropped != 50 {
		t.Fatalf("expected 50 overflow drops, got %d", dropped)
	}

	totalPopped := 0
	for {
		batch := sw.popDeleteBatch(time.Now(), usageInflightBatchLimit)
		if len(batch) == 0 {
			break
		}
		if len(batch) > usageInflightBatchLimit {
			t.Fatalf("batch exceeded limit: %d", len(batch))
		}
		totalPopped += len(batch)
	}
	if totalPopped != usageInflightDeleteQueueCap {
		t.Fatalf("expected %d popped keys, got %d", usageInflightDeleteQueueCap, totalPopped)
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.deleteQueue != nil || sw.deleteSet != nil || sw.deleteHead != 0 {
		t.Fatalf("expected drained queue storage released, got len=%d head=%d set=%d", len(sw.deleteQueue), sw.deleteHead, len(sw.deleteSet))
	}
}

func TestUsageInflightSweeperPrunesClosedStatesWithoutSpin(t *testing.T) {
	sw := newUsageInflightSweeper()
	now := time.Now()
	dueAt := now.Add(time.Minute)
	s := &usageInflightWriteState{
		userID:      1,
		requestID:   "closed-not-unregistered",
		closed:      true,
		nextFlushAt: dueAt,
	}
	sw.mu.Lock()
	sw.registerLocked(s, s.nextFlushAt)
	sw.running = true
	sw.mu.Unlock()

	// Before due time, sweeper returns exact future wake time instead of spinning.
	toSave, nextWake, shouldExit := sw.collectDueAndCheckExit(now)
	if len(toSave) != 0 || !nextWake.Equal(dueAt) || shouldExit {
		t.Fatalf("expected sleep until dueAt without spinning, got toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
	}

	// Once due, closed-only heap prunes the state and exits cleanly without spinning.
	toSave, nextWake, shouldExit = sw.collectDueAndCheckExit(dueAt)
	if len(toSave) != 0 || !nextWake.IsZero() || !shouldExit {
		t.Fatalf("expected closed-only heap to prune and exit cleanly without spinning, got toSave=%d nextWake=%v shouldExit=%v", len(toSave), nextWake, shouldExit)
	}
	sw.mu.Lock()
	defer sw.mu.Unlock()
	if sw.running || sw.activeCount != 0 || len(sw.heap) != 0 {
		t.Fatalf("expected sweeper stopped with empty heap, running=%v active=%d heap=%d", sw.running, sw.activeCount, len(sw.heap))
	}
}

func TestUsageInflightSweeperDeleteQueueOverflowTracksDroppedCount(t *testing.T) {
	sw := newUsageInflightSweeper()
	// Pretend a recent drop warning was already emitted so subsequent drops accumulate
	// in sw.deleteDropped until the next warn window.
	sw.lastDropWarnAt.Store(time.Now().UnixNano())

	sw.mu.Lock()
	// Mark running=true while filling and probing overflow so unregister/enqueueDeletes
	// do not launch a background run() goroutine that races to drain batches between
	// overflow assertions (or leaks into subsequent tests if an assertion fails).
	sw.running = true
	for i := 0; i < usageInflightDeleteQueueCap; i++ {
		if sw.enqueueDeleteLocked(service.UsageInflightKey{UserID: 1, RequestID: fmt.Sprintf("fill-%d", i)}) {
			sw.mu.Unlock()
			t.Fatalf("unexpected drop at %d", i)
		}
	}
	sw.mu.Unlock()
	t.Cleanup(func() {
		for len(sw.popDeleteBatch(time.Now(), usageInflightBatchLimit)) > 0 {
		}
		sw.mu.Lock()
		sw.running = false
		sw.mu.Unlock()
	})

	// Unregistering another persisted state when full must record the drop without panicking.
	sw.unregister(nil, service.UsageInflightKey{UserID: 2, RequestID: "overflow-1"}, true)
	sw.enqueueDeletes([]service.UsageInflightKey{
		{UserID: 2, RequestID: "overflow-2"},
		{UserID: 2, RequestID: "overflow-3"},
	})
	if got := sw.deleteDropped.Load(); got != 3 {
		t.Fatalf("expected 3 tracked delete drops within warn window, got %d", got)
	}

	// Once the warn interval passes, the next drop flushes the accumulated counter via warning log.
	sw.lastDropWarnAt.Store(time.Now().Add(-2 * usageInflightWarnInterval).UnixNano())
	sw.recordDeleteDrop(1)
	if got := sw.deleteDropped.Load(); got != 0 {
		t.Fatalf("expected drop counter reset after throttled warning emit, got %d", got)
	}

	// Drain the synthetic backlog and verify the sweeper transitions cleanly back to idle.
	for len(sw.popDeleteBatch(time.Now(), usageInflightBatchLimit)) > 0 {
	}
	sw.mu.Lock()
	sw.running = false
	sw.mu.Unlock()
	waitForSweeperIdle(t, sw, 2*time.Second)
}

type flakyDeleteUsageInflightStore struct {
	mu           sync.Mutex
	failDeletes  int
	deleteCalls  int
	savedCount   int
	order        []string
	onOrderEvent func(event string)
}

func (s *flakyDeleteUsageInflightStore) Save(ctx context.Context, snap service.UsageInflightSnapshot) error {
	return s.SaveBatch(ctx, []service.UsageInflightSnapshot{snap})
}
func (s *flakyDeleteUsageInflightStore) Delete(ctx context.Context, userID int64, requestID string) error {
	return s.DeleteBatch(ctx, []service.UsageInflightKey{{UserID: userID, RequestID: requestID}})
}
func (s *flakyDeleteUsageInflightStore) ListUser(context.Context, int64) ([]service.UsageInflightSnapshot, error) {
	return nil, nil
}
func (s *flakyDeleteUsageInflightStore) ListAll(context.Context) ([]service.UsageInflightSnapshot, error) {
	return nil, nil
}
func (s *flakyDeleteUsageInflightStore) SaveBatch(_ context.Context, snaps []service.UsageInflightSnapshot) error {
	s.mu.Lock()
	s.savedCount += len(snaps)
	s.order = append(s.order, "save")
	cb := s.onOrderEvent
	s.mu.Unlock()
	if cb != nil {
		cb("save")
	}
	return nil
}
func (s *flakyDeleteUsageInflightStore) DeleteBatch(_ context.Context, _ []service.UsageInflightKey) error {
	s.mu.Lock()
	s.deleteCalls++
	s.order = append(s.order, "delete")
	shouldFail := s.deleteCalls <= s.failDeletes
	cb := s.onOrderEvent
	s.mu.Unlock()
	if cb != nil {
		cb("delete")
	}
	if shouldFail {
		return errors.New("transient redis delete error")
	}
	return nil
}

func TestUsageInflightSweeperRetriesFailedDeletesAndDoesNotStarveSaves(t *testing.T) {
	t.Run("transient delete failure retries and succeeds within bounded attempts", func(t *testing.T) {
		store := &flakyDeleteUsageInflightStore{failDeletes: 1}
		service.SetUsageInflightStore(store)
		t.Cleanup(func() { service.SetUsageInflightStore(nil) })

		sw := newUsageInflightSweeper()
		sw.enqueueDeletes([]service.UsageInflightKey{{UserID: 1, RequestID: "retry-ok"}})
		waitForSweeperIdle(t, sw, 2*time.Second)

		store.mu.Lock()
		calls := store.deleteCalls
		store.mu.Unlock()
		if calls != 2 {
			t.Fatalf("expected 1 failed + 1 retry delete call, got %d", calls)
		}
	})

	t.Run("permanent delete failure stops at bounded max attempts and exits cleanly", func(t *testing.T) {
		store := &flakyDeleteUsageInflightStore{failDeletes: 100}
		service.SetUsageInflightStore(store)
		t.Cleanup(func() { service.SetUsageInflightStore(nil) })

		sw := newUsageInflightSweeper()
		sw.enqueueDeletes([]service.UsageInflightKey{{UserID: 1, RequestID: "retry-cap"}})
		waitForSweeperIdle(t, sw, 2*time.Second)

		store.mu.Lock()
		calls := store.deleteCalls
		store.mu.Unlock()
		if calls != usageInflightDeleteMaxAttempts {
			t.Fatalf("expected exactly %d bounded delete attempts, got %d", usageInflightDeleteMaxAttempts, calls)
		}
	})

	t.Run("delete backlog does not starve due saves in same sweep iteration", func(t *testing.T) {
		savedCh := make(chan struct{}, 1)
		store := &flakyDeleteUsageInflightStore{
			onOrderEvent: func(event string) {
				if event == "save" {
					select {
					case savedCh <- struct{}{}:
					default:
					}
				}
			},
		}
		service.SetUsageInflightStore(store)
		t.Cleanup(func() { service.SetUsageInflightStore(nil) })

		sw := newUsageInflightSweeper()
		dueState := &usageInflightWriteState{
			userID:      7,
			requestID:   "due-save",
			snap:        service.UsageInflightSnapshot{UserID: 7, RequestID: "due-save", StartedAt: time.Now().Add(-2 * time.Second)},
			nextFlushAt: time.Now().Add(-time.Second),
			sweeper:     sw,
		}
		// Preload >2 full delete batches plus 1 due save before starting sweeper.
		sw.mu.Lock()
		sw.registerLocked(dueState, dueState.nextFlushAt)
		for i := 0; i < usageInflightBatchLimit*2+10; i++ {
			sw.enqueueDeleteLocked(service.UsageInflightKey{UserID: 1, RequestID: fmt.Sprintf("del-%d", i)})
		}
		sw.ensureStartedLocked()
		sw.mu.Unlock()

		select {
		case <-savedCh:
		case <-time.After(2 * time.Second):
			t.Fatal("due save was starved by pending delete backlog")
		}

		// Close dueState so sweeper drains and exits cleanly.
		dueState.mu.Lock()
		dueState.closed = true
		dueState.mu.Unlock()
		sw.unregister(dueState, service.UsageInflightKey{UserID: 7, RequestID: "due-save"}, false)
		waitForSweeperIdle(t, sw, 2*time.Second)

		store.mu.Lock()
		order := append([]string(nil), store.order...)
		store.mu.Unlock()
		// Expected order: delete (batch 1), save (dueState), delete (batch 2), delete (batch 3)...
		if len(order) < 2 || order[0] != "delete" || order[1] != "save" {
			t.Fatalf("expected save to interleave immediately after first delete batch without starvation, got order=%v", order)
		}
	})
}

func TestUsageInflightNoteAtomicFastPathAndShardedPool(t *testing.T) {
	pool := newUsageInflightSweeperPool()
	shardsSeen := make(map[*usageInflightSweeper]struct{})
	for i := 0; i < 64; i++ {
		sw := pool.shardFor(int64(i+1), fmt.Sprintf("req-%d", i))
		if sw == nil {
			t.Fatal("nil shard returned")
		}
		shardsSeen[sw] = struct{}{}
	}
	if len(shardsSeen) < 8 {
		t.Fatalf("expected requests to spread across 16 shards, only hit %d", len(shardsSeen))
	}

	// Verify concurrent lock-free note() chunks + snapshotLocked() are race-free
	// and preserve first-token timestamp and total output bytes.
	state := &usageInflightWriteState{
		snap: service.UsageInflightSnapshot{StartedAt: time.Now().Add(-5 * time.Millisecond)},
	}
	hdr := http.Header{"Content-Type": []string{"text/event-stream"}}
	state.note(16, hdr, true) // padding sets stream flag without recording first token or bytes
	state.mu.Lock()
	snap0 := state.snapshotLocked()
	state.mu.Unlock()
	if !snap0.Stream || snap0.FirstTokenMs != nil || snap0.OutputTokens != 0 {
		t.Fatalf("unexpected padding snapshot: %+v", snap0)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 500; i++ {
			state.note(8, hdr, false)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			state.mu.Lock()
			_ = state.snapshotLocked()
			state.mu.Unlock()
		}
	}()
	wg.Wait()

	state.mu.Lock()
	finalSnap := state.snapshotLocked()
	state.mu.Unlock()
	if finalSnap.FirstTokenMs == nil {
		t.Fatal("expected first token ms to be recorded")
	}
	if finalSnap.OutputTokens != 1000 {
		t.Fatalf("expected 500*8/4 = 1000 output tokens, got %d", finalSnap.OutputTokens)
	}
}

// 慢上传大 body 回归：t=1s 首次落盘时 Model/AccountID 均为空，
// 随后解析完 body 写入 Model 或调度出 AccountID 必须毫秒级唤醒 sweeper 补齐快照，
// 无需苦等 15s；一旦两者补齐或请求尚未落盘，不再触发多余唤醒。
func TestTrackUsageInflightNotifyMetadataChangedWakesSweeperPromptly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)

	spy := newSpyUsageInflightBatchStore()
	savedSnaps := make(chan service.UsageInflightSnapshot, 16)
	spy.onSaveBatch = func(snaps []service.UsageInflightSnapshot) {
		for _, snap := range snaps {
			if snap.RequestID == "req-slow-body-meta" {
				savedSnaps <- snap
			}
		}
	}
	service.SetUsageInflightStore(spy)
	t.Cleanup(func() {
		service.SetUsageInflightStore(nil)
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.ClientRequestID, "req-slow-body-meta"))
	defer cancel()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(reqCtx)
	c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 9, UserID: 120})

	stop := trackUsageInflight(c)
	defer stop()

	// Unpersisted fast-path notification (<1s) must not trigger an early flush.
	service.NotifyUsageInflightMetadataChanged(c)
	select {
	case snap := <-savedSnaps:
		t.Fatalf("unexpected flush before initial 1s persist: %+v", snap)
	case <-time.After(150 * time.Millisecond):
	}

	// Wait for the t=1s initial persist with empty Model and AccountID=0.
	var firstSnap service.UsageInflightSnapshot
	select {
	case firstSnap = <-savedSnaps:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial persist")
	}
	if firstSnap.Model != "" || firstSnap.AccountID != 0 {
		t.Fatalf("expected empty model/account on initial persist, got %+v", firstSnap)
	}

	// Simulate slow body finishing: model parsed and published -> sweeper must wake in milliseconds (<< 15s).
	modelCtx := context.WithValue(reqCtx, ctxkey.Model, "deepseek-v4.1-flash")
	c.Set(service.UsageInflightRequestContextKey, modelCtx)
	start := time.Now()
	service.NotifyUsageInflightMetadataChanged(c)

	select {
	case modelSnap := <-savedSnaps:
		if modelSnap.Model != "deepseek-v4.1-flash" || modelSnap.AccountID != 0 {
			t.Fatalf("expected model backfilled with account still 0, got %+v", modelSnap)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("expected millisecond wakeup after model update, took %v", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("sweeper did not wake promptly after model metadata changed")
	}

	// Repeating notification without a newly available AccountID must NOT trigger another save.
	service.NotifyUsageInflightMetadataChanged(c)
	select {
	case dup := <-savedSnaps:
		t.Fatalf("unexpected redundant flush when account still missing: %+v", dup)
	case <-time.After(150 * time.Millisecond):
	}

	// Account selected -> sweeper must wake immediately to backfill AccountID & AccountName.
	acctCtx := context.WithValue(modelCtx, ctxkey.AccountID, int64(77))
	acctCtx = context.WithValue(acctCtx, ctxkey.AccountName, "acct-77")
	c.Set(service.UsageInflightRequestContextKey, acctCtx)
	start = time.Now()
	service.NotifyUsageInflightMetadataChanged(c)

	select {
	case acctSnap := <-savedSnaps:
		if acctSnap.Model != "deepseek-v4.1-flash" || acctSnap.AccountID != 77 || acctSnap.AccountName != "acct-77" {
			t.Fatalf("expected model+account backfilled, got %+v", acctSnap)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("expected millisecond wakeup after account update, took %v", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("sweeper did not wake promptly after account metadata changed")
	}

	// Once both Model and AccountID are persisted, subsequent failover notifications take the lock-free no-op path.
	failoverCtx := context.WithValue(acctCtx, ctxkey.AccountID, int64(88))
	failoverCtx = context.WithValue(failoverCtx, ctxkey.AccountName, "acct-88")
	c.Set(service.UsageInflightRequestContextKey, failoverCtx)
	service.NotifyUsageInflightMetadataChanged(c)
	select {
	case extra := <-savedSnaps:
		t.Fatalf("unexpected extra flush after metadata already complete: %+v", extra)
	case <-time.After(150 * time.Millisecond):
	}

	stop()
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
}

func TestTrackUsageInflightNotifyMetadataChangedConcurrentRaceSafe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	spy := newSpyUsageInflightBatchStore()
	service.SetUsageInflightStore(spy)
	t.Cleanup(func() {
		service.SetUsageInflightStore(nil)
		waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
	})

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			reqCtx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxkey.ClientRequestID, fmt.Sprintf("req-meta-race-%d", idx)))
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)
			c.Set(string(ContextKeyAPIKey), &service.APIKey{ID: 4, UserID: int64(300 + idx)})

			stop := trackUsageInflight(c)
			// Straddle the 1s initial flush window with concurrent metadata updates and cancellation.
			time.Sleep(time.Duration(990+(idx%20)) * time.Millisecond)

			var inner sync.WaitGroup
			inner.Add(2)
			go func() {
				defer inner.Done()
				ctx := context.WithValue(reqCtx, ctxkey.Model, "deepseek-v4.1-flash")
				ctx = context.WithValue(ctx, ctxkey.AccountID, int64(idx+1))
				c.Set(service.UsageInflightRequestContextKey, ctx)
				service.NotifyUsageInflightMetadataChanged(c)
			}()
			go func() {
				defer inner.Done()
				cancel()
			}()
			inner.Wait()
			stop()
		}(i)
	}
	wg.Wait()
	waitForSweeperIdle(t, defaultUsageInflightSweeper, 2*time.Second)
}
