//go:build unit

package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const (
	responsesCancelAffinityBody      = `{"model":"gpt-5.4","stream":true,"input":"hello"}`
	responsesCancelAffinitySessionID = "responses-cancel-affinity"
	responsesCancelAffinityCreated   = "event: response.created\n" +
		`data: {"type":"response.created","response":{"id":"resp_cancel","status":"in_progress","output":[]}}` + "\n\n"
	responsesCancelAffinityDelta = "event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","response_id":"resp_cancel","delta":"hello"}` + "\n\n"
)

// cancelAffinityCloseBody serves fixed SSE frames and then blocks until the
// gateway closes it, returning closeErr from the blocked read.
type cancelAffinityCloseBody struct {
	mu       sync.Mutex
	data     []byte
	closeErr error
	closed   bool
	closedCh chan struct{}
	blocked  chan struct{}
	once     sync.Once
}

func newCancelAffinityCloseBody(closeErr error) *cancelAffinityCloseBody {
	return &cancelAffinityCloseBody{
		data:     []byte(responsesCancelAffinityCreated + responsesCancelAffinityDelta),
		closeErr: closeErr,
		closedCh: make(chan struct{}),
		blocked:  make(chan struct{}),
	}
}

func (b *cancelAffinityCloseBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		b.mu.Unlock()
		return n, nil
	}
	b.mu.Unlock()
	b.once.Do(func() { close(b.blocked) })
	<-b.closedCh
	return 0, b.closeErr
}

func (b *cancelAffinityCloseBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		close(b.closedCh)
	}
	return nil
}

// cancelAffinityReadErrorBody serves the same output and then returns readErr
// from a read that is not caused by Close (the client stays online).
type cancelAffinityReadErrorBody struct {
	data    string
	readErr error
}

func (b *cancelAffinityReadErrorBody) Read(p []byte) (int, error) {
	if len(b.data) > 0 {
		n := copy(p, []byte(b.data))
		b.data = b.data[n:]
		return n, nil
	}
	if b.readErr != nil {
		err := b.readErr
		b.readErr = nil
		return 0, err
	}
	return 0, io.EOF
}

func (b *cancelAffinityReadErrorBody) Close() error { return nil }

type cancelAffinityUpstream struct {
	service.HTTPUpstream
	mu      sync.Mutex
	calls   []int64
	body    func() io.ReadCloser
	callsCh chan int64
}

func (u *cancelAffinityUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.calls = append(u.calls, accountID)
	u.mu.Unlock()
	if u.callsCh != nil {
		u.callsCh <- accountID
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "X-Request-Id": []string{"rid-cancel-affinity"}},
		Body:       u.body(),
		Request:    req,
	}, nil
}

func (u *cancelAffinityUpstream) DoWithTLS(req *http.Request, proxy string, accountID int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, accountID, concurrency)
}

func (u *cancelAffinityUpstream) callIDs() []int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]int64(nil), u.calls...)
}

type cancelAffinityGinWriter struct {
	gin.ResponseWriter
	mu        sync.Mutex
	seen      bytes.Buffer
	readyOnce sync.Once
	ready     chan struct{}
}

func (w *cancelAffinityGinWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.mu.Lock()
	if n > 0 {
		_, _ = w.seen.Write(p[:n])
	}
	hasDelta := bytes.Contains(w.seen.Bytes(), []byte("response.output_text.delta"))
	w.mu.Unlock()
	if hasDelta {
		w.readyOnce.Do(func() { close(w.ready) })
	}
	return n, err
}

func (w *cancelAffinityGinWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func newResponsesCancelAffinityFixture(t *testing.T, upstream service.HTTPUpstream) (*OpenAIGatewayHandler, *client4xxAffinitySpyCache, *client4xxSlotTrackingConcurrencyCache, *service.APIKey, int64) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	groupID := int64(6101)
	userID := int64(9101)
	group := &service.Group{
		ID:                             groupID,
		Name:                           "openai-cancel-affinity-test",
		Platform:                       service.PlatformOpenAI,
		Status:                         service.StatusActive,
		Hydrated:                       true,
		RateMultiplier:                 1.0,
		AllowMessagesDispatch:          true,
		CrossProtocolConversionEnabled: true,
	}
	newAccount := func(id int64, name string, priority int) *service.Account {
		return &service.Account{
			ID:            id,
			Name:          name,
			Platform:      service.PlatformOpenAI,
			Type:          service.AccountTypeAPIKey,
			Status:        service.StatusActive,
			Schedulable:   true,
			Concurrency:   5,
			Priority:      priority,
			GroupIDs:      []int64{groupID},
			AccountGroups: []service.AccountGroup{{AccountID: id, GroupID: groupID}},
			Credentials:   map[string]any{"api_key": "fixture-key", "base_url": "https://api.openai.com"},
			Extra:         map[string]any{"openai_passthrough": true, "openai_responses_supported": true},
		}
	}
	acc1 := newAccount(1001, "openai-passthrough-1", 1)
	acc2 := newAccount(1002, "openai-passthrough-2", 10)

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxAccountSwitches = 1
	cfg.Gateway.MaxLineSize = 1024 * 1024
	cfg.Security.URLAllowlist.Enabled = false

	cache := newClient4xxAffinitySpyCache()
	slotCache := &client4xxSlotTrackingConcurrencyCache{}
	concurrencySvc := service.NewConcurrencyService(slotCache)
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	snapshot := service.NewSchedulerSnapshotService(&fakeSchedulerCache{accounts: []*service.Account{acc1, acc2}}, nil, nil, nil, nil)

	gatewaySvc := service.NewOpenAIGatewayService(
		nil, nil, nil, nil, nil, nil, cache, cfg, snapshot, concurrencySvc,
		service.NewBillingService(cfg, nil), nil, billingCache,
		upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	h := NewOpenAIGatewayHandler(
		gatewaySvc, concurrencySvc, billingCache,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)
	h.maxAccountSwitches = 1
	key := &service.APIKey{
		ID:      7101,
		UserID:  userID,
		GroupID: &groupID,
		Group:   group,
		Status:  service.StatusActive,
		User:    &service.User{ID: userID, Status: service.StatusActive, Concurrency: 10, Balance: 100},
	}
	return h, cache, slotCache, key, groupID
}

func responsesCancelAffinitySessionHash(t *testing.T, h *OpenAIGatewayHandler, body []byte) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("session_id", responsesCancelAffinitySessionID)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	return h.gatewayService.GenerateSessionHash(c, body)
}

func newResponsesCancelAffinityRequest(t *testing.T, ctx context.Context, key *service.APIKey, writer **cancelAffinityGinWriter) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader([]byte(responsesCancelAffinityBody))).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("session_id", responsesCancelAffinitySessionID)
	reqCtx := context.WithValue(req.Context(), ctxkey.Group, key.Group)
	reqCtx = context.WithValue(reqCtx, ctxkey.UserID, key.UserID)
	c.Request = req.WithContext(reqCtx)
	c.Set(string(middleware2.ContextKeyAPIKey), key)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: key.UserID, Concurrency: 10})
	w := &cancelAffinityGinWriter{ResponseWriter: c.Writer, ready: make(chan struct{})}
	c.Writer = w
	if writer != nil {
		*writer = w
	}
	return c, rec
}

// A client cancel after output must preserve the sticky binding and record no
// failed-user entry for the upstream account, for every close-induced read
// result described in the issue.
func TestOpenAIGatewayHandlerResponses_ClientCancelPassthroughPreservesAffinity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		closeErr error
	}{
		{name: "io.ErrClosedPipe", closeErr: io.ErrClosedPipe},
		{name: "net.ErrClosed", closeErr: net.ErrClosed},
		{name: "io.EOF", closeErr: io.EOF},
		{name: "context.Canceled", closeErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closers := make(chan *cancelAffinityCloseBody, 2)
			upstream := &cancelAffinityUpstream{body: func() io.ReadCloser {
				body := newCancelAffinityCloseBody(tc.closeErr)
				closers <- body
				return body
			}}
			h, cache, slotCache, key, groupID := newResponsesCancelAffinityFixture(t, upstream)

			body := []byte(responsesCancelAffinityBody)
			sessionHash := responsesCancelAffinitySessionHash(t, h, body)
			require.NotEmpty(t, sessionHash)
			sessionKey := "openai:" + sessionHash
			require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, sessionKey, 1001, time.Hour))

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var writer *cancelAffinityGinWriter
			c, _ := newResponsesCancelAffinityRequest(t, ctx, key, &writer)
			done := make(chan struct{})
			go func() {
				h.Responses(c)
				close(done)
			}()

			var closeBody *cancelAffinityCloseBody
			select {
			case closeBody = <-closers:
			case <-done:
				t.Fatal("handler returned before reaching the upstream stream")
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not reach the upstream stream")
			}
			select {
			case <-writer.ready:
			case <-done:
				t.Fatal("handler returned before writing output")
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not write output before cancel")
			}
			select {
			case <-closeBody.blocked:
			case <-done:
				t.Fatal("handler returned before blocking on the upstream read")
			case <-time.After(5 * time.Second):
				t.Fatal("handler never blocked on the next upstream read")
			}
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not return after client cancellation")
			}

			require.Equal(t, []int64{1001}, upstream.callIDs(), "the canceled request must not fail over to account 1002")
			require.Zero(t, cache.invalidationCount(), "client cancel must not invalidate session affinity or write failed-user records")
			require.Empty(t, cache.failedForUser(groupID, key.UserID))
			require.Equal(t, int64(1001), cache.binding(groupID, sessionKey), "the session must stay pinned to account 1001")
			require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load(), "account slot must be released")
		})
	}
}

// Reverse control: with the client still online, an upstream read failure after
// output must still invalidate affinity and record the failed account.
func TestOpenAIGatewayHandlerResponses_UpstreamStreamFailureStillInvalidatesAffinity(t *testing.T) {
	upstream := &cancelAffinityUpstream{body: func() io.ReadCloser {
		return &cancelAffinityReadErrorBody{
			data:    responsesCancelAffinityCreated + responsesCancelAffinityDelta,
			readErr: errors.New("connection reset by peer"),
		}
	}}
	h, cache, slotCache, key, groupID := newResponsesCancelAffinityFixture(t, upstream)
	body := []byte(responsesCancelAffinityBody)
	sessionHash := responsesCancelAffinitySessionHash(t, h, body)
	require.NotEmpty(t, sessionHash)
	sessionKey := "openai:" + sessionHash
	require.NoError(t, cache.SetSessionAccountID(context.Background(), groupID, sessionKey, 1001, time.Hour))

	c, _ := newResponsesCancelAffinityRequest(t, context.Background(), key, nil)
	h.Responses(c)

	require.Equal(t, []int64{1001}, upstream.callIDs())
	require.Greater(t, cache.invalidationCount(), 0, "a real upstream stream failure must invalidate affinity")
	require.Contains(t, cache.failedForUser(groupID, key.UserID), int64(1001))
	require.Zero(t, cache.binding(groupID, sessionKey), "failed session binding must be cleared")
	require.Equal(t, slotCache.accountAcquired.Load(), slotCache.accountReleased.Load())
}
