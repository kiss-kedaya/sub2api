package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// directTestHTTPUpstream forwards requests to a local httptest.Server using req.Context()
// directly so tests observe real net/http cancellation semantics.
type directTestHTTPUpstream struct {
	target *url.URL
}

func (u *directTestHTTPUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme = u.target.Scheme
	out.URL.Host = u.target.Host
	out.Host = ""
	out.RequestURI = ""
	return http.DefaultClient.Do(out)
}

func (u *directTestHTTPUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

// blockingAnthropicUpstream blocks after receiving a request until released or canceled.
type blockingAnthropicUpstream struct {
	server   *httptest.Server
	received chan struct{}
	release  chan struct{}
	canceled chan struct{}
}

const nonStreamDrainUpstreamJSON = `{"id":"msg_drain","type":"message","model":"claude-3-5-sonnet-latest","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":120,"output_tokens":34,"cache_read_input_tokens":5}}`

func newBlockingAnthropicUpstream(t *testing.T) *blockingAnthropicUpstream {
	t.Helper()
	u := &blockingAnthropicUpstream{
		received: make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	var receivedOnce, canceledOnce sync.Once
	u.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		receivedOnce.Do(func() { close(u.received) })
		select {
		case <-u.release:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("x-request-id", "rid-drain")
			_, _ = io.WriteString(w, nonStreamDrainUpstreamJSON)
		case <-r.Context().Done():
			canceledOnce.Do(func() { close(u.canceled) })
		}
	}))
	t.Cleanup(u.server.Close)
	return u
}

func (u *blockingAnthropicUpstream) httpUpstream(t *testing.T) *directTestHTTPUpstream {
	t.Helper()
	target, err := url.Parse(u.server.URL)
	require.NoError(t, err)
	return &directTestHTTPUpstream{target: target}
}

type forwardOutcome struct {
	result *ForwardResult
	err    error
}

func startNonStreamPassthroughForward(t *testing.T, upstream *blockingAnthropicUpstream, clientCtx context.Context) (<-chan forwardOutcome, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(clientCtx)

	svc := &GatewayService{
		cfg:              &config.Config{},
		httpUpstream:     upstream.httpUpstream(t),
		rateLimitService: &RateLimitService{},
	}
	body := []byte(`{"model":"claude-3-5-sonnet-latest","stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`)
	done := make(chan forwardOutcome, 1)
	go func() {
		result, err := svc.forwardAnthropicAPIKeyPassthroughWithInput(clientCtx, c, newAnthropicAPIKeyAccountForTest(), anthropicPassthroughForwardInput{
			Body:          body,
			RequestModel:  "claude-3-5-sonnet-latest",
			OriginalModel: "claude-3-5-sonnet-latest",
			RequestStream: false,
			StartTime:     time.Now(),
		})
		done <- forwardOutcome{result: result, err: err}
	}()
	return done, rec
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitOutcome(t *testing.T, ch <-chan forwardOutcome) forwardOutcome {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Forward to return")
		return forwardOutcome{}
	}
}

func TestNonStreamDisconnectDrain_ClientCancelKeepsUpstreamAndReturnsUsage(t *testing.T) {
	upstream := newBlockingAnthropicUpstream(t)
	clientCtx, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 5*time.Second)
	require.NotNil(t, drain)
	defer drain.Stop()

	done, _ := startNonStreamPassthroughForward(t, upstream, drainCtx)
	waitClosed(t, upstream.received, "upstream request")

	cancelClient()
	// 客户端已断开：上游请求不能跟着被取消。
	select {
	case <-upstream.canceled:
		t.Fatal("upstream request was cancelled after the client disconnected")
	case out := <-done:
		t.Fatalf("Forward returned before upstream finished: result=%v err=%v", out.result, out.err)
	case <-time.After(250 * time.Millisecond):
	}
	disconnectedAt, ok := drain.DisconnectedAt()
	require.True(t, ok)
	require.False(t, drain.TimedOut())

	close(upstream.release)
	out := waitOutcome(t, done)
	require.NoError(t, out.err)
	require.NotNil(t, out.result)
	require.Equal(t, 120, out.result.Usage.InputTokens)
	require.Equal(t, 34, out.result.Usage.OutputTokens)
	require.Equal(t, 5, out.result.Usage.CacheReadInputTokens)
	require.Equal(t, "rid-drain", out.result.RequestID)
	require.False(t, out.result.Stream)
	require.False(t, out.result.ClientDisconnect)
	require.GreaterOrEqual(t, time.Since(disconnectedAt), 250*time.Millisecond)
}

func TestNonStreamDisconnectDrain_DisabledCancelsUpstreamWithClient(t *testing.T) {
	upstream := newBlockingAnthropicUpstream(t)
	clientCtx, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()

	// 未开启续跑（如 OpenAI 网关入口或配置为 0）：保持原行为，客户端断开即取消上游。
	done, _ := startNonStreamPassthroughForward(t, upstream, clientCtx)
	waitClosed(t, upstream.received, "upstream request")

	cancelClient()
	waitClosed(t, upstream.canceled, "upstream cancellation")
	out := waitOutcome(t, done)
	require.Error(t, out.err)
}

func TestNonStreamDisconnectDrain_TimeoutCancelsUpstream(t *testing.T) {
	upstream := newBlockingAnthropicUpstream(t)
	clientCtx, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	const drainTimeout = 300 * time.Millisecond
	drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, drainTimeout)
	require.NotNil(t, drain)
	defer drain.Stop()

	done, _ := startNonStreamPassthroughForward(t, upstream, drainCtx)
	waitClosed(t, upstream.received, "upstream request")

	cancelledAt := time.Now()
	cancelClient()
	// 上游一直不返回：超过后台等待上限后上游请求被取消，且不伪造估算计费结果。
	waitClosed(t, upstream.canceled, "upstream cancellation after drain timeout")
	require.GreaterOrEqual(t, time.Since(cancelledAt), drainTimeout-20*time.Millisecond)
	require.Less(t, time.Since(cancelledAt), 10*time.Second)
	out := waitOutcome(t, done)
	require.Error(t, out.err)
	require.Nil(t, out.result)
	require.True(t, drain.TimedOut())
}

func TestNonStreamDisconnectDrain_APIKeySlotLeaseLostStillCancelsUpstream(t *testing.T) {
	upstream := newBlockingAnthropicUpstream(t)
	clientCtx, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	ownerCtx, stopOwner := WithAPIKeyAdmissionOwner(clientCtx)
	defer stopOwner()
	owner, ok := apiKeyAdmissionOwnerFromContext(ownerCtx)
	require.True(t, ok)

	drainCtx, drain := WithNonStreamDisconnectDrain(ownerCtx, 5*time.Second)
	require.NotNil(t, drain)
	defer drain.Stop()

	done, _ := startNonStreamPassthroughForward(t, upstream, drainCtx)
	waitClosed(t, upstream.received, "upstream request")

	// 客户端先断开：上游继续存活。
	cancelClient()
	select {
	case <-upstream.canceled:
		t.Fatal("upstream must survive ordinary client disconnect while drain is active")
	case <-time.After(150 * time.Millisecond):
	}

	// API Key 并发槽租约丢失：即使已与客户端解绑，也必须立即取消上游请求。
	owner.cancel(ErrAPIKeySlotLeaseLost)
	waitClosed(t, upstream.canceled, "upstream cancellation on API key lease loss")
	out := waitOutcome(t, done)
	require.Error(t, out.err)
	require.Nil(t, out.result)
	require.True(t, APIKeySlotLeaseLost(drainCtx))
	require.False(t, drain.TimedOut())
}

func TestDetachStreamUpstreamContext_NonStreamDrainPolicy(t *testing.T) {
	t.Run("non-stream without drain follows client", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		upstreamCtx, release := detachStreamUpstreamContext(clientCtx, false)
		defer release()
		cancel()
		require.Error(t, upstreamCtx.Err())
	})

	t.Run("non-stream with drain survives client cancel and early builder release until drain timeout", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 200*time.Millisecond)
		defer drain.Stop()
		upstreamCtx, release := detachStreamUpstreamContext(drainCtx, false)
		// 模拟部分调用方在 http.NewRequestWithContext 之后、Do() 之前立刻调用 release()：
		// 不得提前取消 upstreamCtx，也不得破坏 drain.Timeout 定时取消。
		release()

		require.NoError(t, upstreamCtx.Err())
		cancel()
		require.NoError(t, upstreamCtx.Err())
		require.Eventually(t, func() bool { return upstreamCtx.Err() != nil }, 5*time.Second, 10*time.Millisecond)
		require.ErrorIs(t, context.Cause(upstreamCtx), context.DeadlineExceeded)
		require.True(t, drain.TimedOut())
	})

	t.Run("non-stream with drain preserves apiKeyAdmissionOwner lease loss", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ownerCtx, stopOwner := WithAPIKeyAdmissionOwner(clientCtx)
		defer stopOwner()
		owner, ok := apiKeyAdmissionOwnerFromContext(ownerCtx)
		require.True(t, ok)

		drainCtx, drain := WithNonStreamDisconnectDrain(ownerCtx, time.Hour)
		defer drain.Stop()
		upstreamCtx, release := detachStreamUpstreamContext(drainCtx, false)
		release()

		cancel()
		require.NoError(t, upstreamCtx.Err())
		owner.cancel(ErrAPIKeySlotLeaseLost)
		require.ErrorIs(t, context.Cause(upstreamCtx), ErrAPIKeySlotLeaseLost)
	})

	t.Run("stream keeps detachAPIKeyUpstreamContext semantics even when a non-stream drain is attached", func(t *testing.T) {
		clientCtx, cancel := context.WithCancel(context.Background())
		drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 50*time.Millisecond)
		defer drain.Stop()
		upstreamCtx, release := detachStreamUpstreamContext(drainCtx, true)
		defer release()

		cancel()
		time.Sleep(150 * time.Millisecond)
		require.NoError(t, upstreamCtx.Err(), "stream detach must not inherit the non-stream drain timeout")
	})
}

func TestWithNonStreamDisconnectDrain_DisabledAndDisconnectTime(t *testing.T) {
	ctx := context.Background()
	got, drain := WithNonStreamDisconnectDrain(ctx, 0)
	require.Nil(t, drain)
	require.Equal(t, ctx, got)
	require.Nil(t, NonStreamDisconnectDrainFromContext(got))

	clientCtx, cancel := context.WithCancel(context.Background())
	drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, time.Minute)
	require.NotNil(t, drain)
	require.Same(t, drain, NonStreamDisconnectDrainFromContext(drainCtx))
	_, ok := drain.DisconnectedAt()
	require.False(t, ok)
	cancel()
	require.Eventually(t, func() bool { _, ok := drain.DisconnectedAt(); return ok }, time.Second, 5*time.Millisecond)
	drain.Stop()
	drain.Stop() // idempotent
	require.False(t, drain.TimedOut())
}

func TestNonStreamDisconnectDrain_ZeroOutputWaivePolicyInteraction(t *testing.T) {
	settings := ZeroOutputBillingSettings{DefaultPolicy: ZeroOutputPolicyWaiveAlways}
	account := &Account{ID: 501, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	t.Run("real output tokens after disconnect bills normally", func(t *testing.T) {
		decision := evaluateZeroOutputBillingWaive(zeroOutputBillingWaiveInput{
			UsageLog:        &UsageLog{Model: "claude-sonnet-4.5", InputTokens: 321, OutputTokens: 45},
			Cost:            &CostBreakdown{BillingMode: string(BillingModeToken), TotalCost: 0.01, ActualCost: 0.01},
			Account:         account,
			BillingSettings: settings,
		})
		require.False(t, decision.WaiveUser, "real output tokens from completed upstream response must not be waived")
	})

	t.Run("zero output tokens still waived by existing guard", func(t *testing.T) {
		decision := evaluateZeroOutputBillingWaive(zeroOutputBillingWaiveInput{
			UsageLog:        &UsageLog{Model: "claude-sonnet-4.5", InputTokens: 321, OutputTokens: 0},
			Cost:            &CostBreakdown{BillingMode: string(BillingModeToken), TotalCost: 0.01, ActualCost: 0.01},
			Account:         account,
			BillingSettings: settings,
		})
		require.True(t, decision.WaiveUser, "upstream 0-output response must still be protected by zero-output guard")
		require.Equal(t, "upstream_zero_output", decision.WaiveReason)
	})
}

func TestNonStreamDisconnectDrain_TimeoutDoesNotPolluteOpsOrFailover(t *testing.T) {
	t.Run("client deadline plus drain timeout returns non-failover error with zero ops errors", func(t *testing.T) {
		upstream := newBlockingAnthropicUpstream(t)
		// Client expires with DeadlineExceeded while drain cancels with context.Canceled;
		// upstream.drainEnded() must bypass handleAnthropicUpstreamTransportError completely.
		clientCtx, cancelClient := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancelClient()
		drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 150*time.Millisecond)
		defer drain.Stop()

		gin.SetMode(gin.TestMode)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(drainCtx)

		svc := &GatewayService{
			cfg:              &config.Config{},
			httpUpstream:     upstream.httpUpstream(t),
			rateLimitService: &RateLimitService{},
		}
		body := []byte(`{"model":"claude-3-5-sonnet-latest","stream":false,"messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`)
		result, err := svc.forwardAnthropicAPIKeyPassthroughWithInput(drainCtx, c, newAnthropicAPIKeyAccountForTest(), anthropicPassthroughForwardInput{
			Body:          body,
			RequestModel:  "claude-3-5-sonnet-latest",
			OriginalModel: "claude-3-5-sonnet-latest",
			RequestStream: false,
			StartTime:     time.Now(),
		})
		require.Error(t, err)
		require.Nil(t, result)
		require.True(t, drain.TimedOut())
		var failoverErr *UpstreamFailoverError
		require.False(t, errors.As(err, &failoverErr), "drain timeout must never return UpstreamFailoverError")
		_, hasOpsErr := c.Get(OpsUpstreamErrorsKey)
		require.False(t, hasOpsErr, "drain timeout must not pollute ops_error_logs")
	})
}

func TestNonStreamDisconnectDrain_BufferedSSENoFabricatedBilling(t *testing.T) {
	const (
		partialSSE = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_buf\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-3-5-sonnet-latest\",\"content\":[],\"usage\":{\"input_tokens\":120,\"output_tokens\":0}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n"
		finalSSE   = "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":34}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	)

	svc := &GatewayService{cfg: &config.Config{}}
	estimate := anthropicEstimateSource{
		account: &Account{ID: 99, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		model:   "claude-3-5-sonnet-latest",
		body:    []byte(`{"model":"claude-3-5-sonnet-latest","messages":[{"role":"user","content":"long prompt text for estimation"}]}`),
	}

	type runner struct {
		name string
		run  func(c *gin.Context, resp *http.Response) (*ForwardResult, error)
	}
	runners := []runner{
		{
			name: "chat_completions",
			run: func(c *gin.Context, resp *http.Response) (*ForwardResult, error) {
				return svc.handleCCBufferedFromAnthropic(resp, c, "claude-3-5-sonnet-latest", "claude-3-5-sonnet-latest", nil, time.Now(), estimate)
			},
		},
		{
			name: "responses",
			run: func(c *gin.Context, resp *http.Response) (*ForwardResult, error) {
				return svc.handleResponsesBufferedStreamingResponse(resp, c, "claude-3-5-sonnet-latest", "claude-3-5-sonnet-latest", nil, time.Now(), apicompat.ResponsesClientToolMapping{}, estimate)
			},
		},
	}

	for _, r := range runners {
		t.Run(r.name+"/drain_timeout_zero_bytes_unbilled", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			clientCtx, cancelClient := context.WithCancel(context.Background())
			defer cancelClient()
			drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 120*time.Millisecond)
			defer drain.Stop()

			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/test", nil).WithContext(drainCtx)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"x-request-id": []string{"rid-zero"}}, Body: pr}

			done := make(chan forwardOutcome, 1)
			go func() {
				res, err := r.run(c, resp)
				done <- forwardOutcome{result: res, err: err}
			}()

			cancelClient()
			out := waitOutcome(t, done)
			require.ErrorIs(t, out.err, context.DeadlineExceeded)
			require.Nil(t, out.result, "must not fabricate estimated ForwardResult on drain timeout")
			require.True(t, drain.TimedOut())
		})

		t.Run(r.name+"/drain_timeout_partial_before_message_stop_unbilled", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			clientCtx, cancelClient := context.WithCancel(context.Background())
			defer cancelClient()
			drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 120*time.Millisecond)
			defer drain.Stop()

			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/test", nil).WithContext(drainCtx)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"x-request-id": []string{"rid-partial"}}, Body: pr}

			done := make(chan forwardOutcome, 1)
			go func() {
				res, err := r.run(c, resp)
				done <- forwardOutcome{result: res, err: err}
			}()

			_, err := io.WriteString(pw, partialSSE)
			require.NoError(t, err)
			cancelClient()
			out := waitOutcome(t, done)
			require.ErrorIs(t, out.err, context.DeadlineExceeded)
			require.Nil(t, out.result, "must not fabricate estimated ForwardResult when drain times out pre-message_stop")
			require.True(t, drain.TimedOut())
		})

		t.Run(r.name+"/upstream_empty_eof_after_disconnect_unbilled", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			clientCtx, cancelClient := context.WithCancel(context.Background())
			defer cancelClient()
			drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 5*time.Second)
			defer drain.Stop()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/test", nil).WithContext(drainCtx)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"x-request-id": []string{"rid-eof"}}, Body: io.NopCloser(strings.NewReader(""))}

			cancelClient()
			require.Eventually(t, func() bool { _, ok := drain.DisconnectedAt(); return ok }, time.Second, 5*time.Millisecond)
			res, err := r.run(c, resp)
			require.Error(t, err)
			require.Nil(t, res, "upstream 0-byte EOF after client disconnect must stay unbilled")
			require.False(t, drain.TimedOut())
		})

		t.Run(r.name+"/completes_after_disconnect_bills_real_usage", func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			clientCtx, cancelClient := context.WithCancel(context.Background())
			defer cancelClient()
			drainCtx, drain := WithNonStreamDisconnectDrain(clientCtx, 5*time.Second)
			defer drain.Stop()

			pr, pw := io.Pipe()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/test", nil).WithContext(drainCtx)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"x-request-id": []string{"rid-ok"}}, Body: pr}

			done := make(chan forwardOutcome, 1)
			go func() {
				res, err := r.run(c, resp)
				done <- forwardOutcome{result: res, err: err}
			}()

			_, err := io.WriteString(pw, partialSSE)
			require.NoError(t, err)
			cancelClient()
			require.Eventually(t, func() bool { _, ok := drain.DisconnectedAt(); return ok }, time.Second, 5*time.Millisecond)
			time.Sleep(50 * time.Millisecond)
			_, err = io.WriteString(pw, finalSSE)
			require.NoError(t, err)
			require.NoError(t, pw.Close())

			out := waitOutcome(t, done)
			require.NoError(t, out.err)
			require.NotNil(t, out.result)
			require.False(t, out.result.ClientDisconnect)
			require.Equal(t, 120, out.result.Usage.InputTokens)
			require.Equal(t, 34, out.result.Usage.OutputTokens)
		})
	}
}
