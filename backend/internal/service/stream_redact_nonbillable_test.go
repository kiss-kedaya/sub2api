//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func bindGroupRedactOnContext(c *gin.Context, platform string, redact bool) {
	group := &Group{
		ID:                   901,
		Platform:             platform,
		RedactUpstreamErrors: redact,
	}
	c.Set("api_key", &APIKey{ID: 901, Group: group})
	if c.Request != nil {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, group))
	}
}

func buildBedrockExceptionEventStreamFrame(headerName, headerVal string, payload []byte) []byte {
	var headers bytes.Buffer
	pairs := [][2]string{{headerName, headerVal}}
	if headerName == ":exception-type" {
		pairs = append(pairs, [2]string{":message-type", "exception"})
	}
	for _, h := range pairs {
		_ = headers.WriteByte(byte(len(h[0])))
		_, _ = headers.WriteString(h[0])
		_ = headers.WriteByte(7) // string
		_ = binary.Write(&headers, binary.BigEndian, uint16(len(h[1])))
		_, _ = headers.WriteString(h[1])
	}
	var prelude bytes.Buffer
	_ = binary.Write(&prelude, binary.BigEndian, uint32(12+headers.Len()+len(payload)+4))
	_ = binary.Write(&prelude, binary.BigEndian, uint32(headers.Len()))
	table := crc32.MakeTable(crc32.IEEE)
	var frame bytes.Buffer
	_, _ = frame.Write(prelude.Bytes())
	_ = binary.Write(&frame, binary.BigEndian, crc32.Checksum(prelude.Bytes(), table))
	_, _ = frame.Write(headers.Bytes())
	_, _ = frame.Write(payload)
	_ = binary.Write(&frame, binary.BigEndian, crc32.Checksum(frame.Bytes(), table))
	return frame.Bytes()
}

func TestOpenAIWSIngress_RedactUpstreamErrors_EnabledVsDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const relayHost = "relay.internal.example"
	const relayReqID = "20261201150000112233"
	errorFrame := []byte(`{"type":"error","error":{"type":"new_api_error","code":"server_error","message":"failed via https://` + relayHost + `/v1 (request id: ` + relayReqID + `)"}}`)
	failedFrame := []byte(`{"type":"response.failed","sequence_number":3,"response":{"id":"resp_redact_1","status":"failed","usage":{"input_tokens":42,"output_tokens":0},"error":{"type":"new_api_error","code":"server_error","message":"upstream https://` + relayHost + `/v1 failed (request id: ` + relayReqID + `)"}}}`)

	for _, redact := range []bool{true, false} {
		name := "redact_off"
		if redact {
			name = "redact_on"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(context.Canceled)

			cfg := passthroughLifecycleConfig()
			cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
			cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1

			account := passthroughLifecycleAccount()
			account.Extra["openai_apikey_responses_websockets_v2_mode"] = OpenAIWSIngressModeCtxPool
			repo := &openAIWSIngressCapacityShedRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{*account}}}
			pool := newOpenAIWSConnPool(cfg)
			events := [][]byte{
				[]byte(`{"type":"response.output_text.delta","delta":"partial"}`),
				append([]byte(nil), errorFrame...),
				append([]byte(nil), failedFrame...),
			}
			pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: &openAIWSCaptureConn{events: events}})
			svc := &OpenAIGatewayService{
				cfg:              cfg,
				accountRepo:      repo,
				rateLimitService: &RateLimitService{accountRepo: repo},
				httpUpstream:     &httpUpstreamRecorder{},
				cache:            &stubGatewayCache{},
				openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
				toolCorrector:    NewCodexToolCorrector(),
				openaiWSPool:     pool,
			}

			results := make(chan *OpenAIForwardResult, 1)
			server, finished := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(c *gin.Context) *OpenAIWSIngressHooks {
				bindGroupRedactOnContext(c, PlatformOpenAI, redact)
				return &OpenAIWSIngressHooks{
					AfterTurn: func(_ int, result *OpenAIForwardResult, _ error) {
						results <- result
					},
				}
			})
			defer server.Close()

			client := dialPassthroughLifecycleClient(t, server)
			defer func() { _ = client.CloseNow() }()

			var frames [][]byte
			for len(frames) < len(events) {
				frame, err := readPassthroughLifecycleFrame(t, client, 3*time.Second)
				require.NoError(t, err)
				frames = append(frames, frame)
				if gjson.GetBytes(frame, "type").String() == "response.failed" {
					break
				}
			}
			require.Len(t, frames, 3)
			require.Equal(t, string(events[0]), string(frames[0]))

			for _, f := range frames[1:] {
				body := string(f)
				if redact {
					require.NotContains(t, body, relayHost)
					require.NotContains(t, body, relayReqID)
					require.NotContains(t, body, "new_api_error")
				} else {
					require.Contains(t, body, relayHost)
					require.Contains(t, body, relayReqID)
				}
			}

			select {
			case res := <-results:
				require.NotNil(t, res)
				require.True(t, res.NonBillableUpstreamError, "non-policy response.failed must waive billing")
				require.Equal(t, 42, res.Usage.InputTokens)
			case <-time.After(3 * time.Second):
				t.Fatal("missing AfterTurn result")
			}

			_ = client.CloseNow()
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("ws server did not exit")
			}
		})
	}
}

func TestOpenAIWSIngress_NonBillableVsBillableScenarios(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runScenario := func(t *testing.T, events [][]byte, withFailingPreauth bool) (*OpenAIForwardResult, error) {
		t.Helper()
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(context.Canceled)

		cfg := passthroughLifecycleConfig()
		cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
		cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1

		account := passthroughLifecycleAccount()
		account.Extra["openai_apikey_responses_websockets_v2_mode"] = OpenAIWSIngressModeCtxPool
		repo := &openAIWSIngressCapacityShedRepo{stubOpenAIAccountRepo: stubOpenAIAccountRepo{accounts: []Account{*account}}}
		pool := newOpenAIWSConnPool(cfg)
		pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: &openAIWSCaptureConn{events: events}})
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			accountRepo:      repo,
			rateLimitService: &RateLimitService{accountRepo: repo},
			httpUpstream:     &httpUpstreamRecorder{},
			cache:            &stubGatewayCache{},
			openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
			toolCorrector:    NewCodexToolCorrector(),
			openaiWSPool:     pool,
		}

		type turnOutcome struct {
			res *OpenAIForwardResult
			err error
		}
		outcomes := make(chan turnOutcome, 1)
		server, finished := startPassthroughLifecycleServerWithHooks(t, ctx, svc, account, func(c *gin.Context) *OpenAIWSIngressHooks {
			if withFailingPreauth {
				guard, _ := newFailingStreamPreauthGuard(t)
				c.Request = c.Request.WithContext(ContextWithBalancePreauthorizationGuard(c.Request.Context(), guard))
			}
			return &OpenAIWSIngressHooks{
				AfterTurn: func(_ int, result *OpenAIForwardResult, turnErr error) {
					outcomes <- turnOutcome{res: result, err: turnErr}
				},
			}
		})
		defer server.Close()

		client := dialPassthroughLifecycleClient(t, server)
		defer func() { _ = client.CloseNow() }()

		go func() {
			for {
				_, _, err := client.Read(ctx)
				if err != nil {
					return
				}
			}
		}()

		var got turnOutcome
		select {
		case got = <-outcomes:
		case <-time.After(3 * time.Second):
			t.Fatal("missing AfterTurn outcome")
		}
		_ = client.CloseNow()
		select {
		case <-finished:
		case <-time.After(3 * time.Second):
			t.Fatal("ws server did not exit")
		}
		return got.res, got.err
	}

	t.Run("normal_completed_is_billable", func(t *testing.T) {
		res, err := runScenario(t, [][]byte{
			[]byte(`{"type":"response.output_text.delta","delta":"hello"}`),
			[]byte(`{"type":"response.completed","response":{"id":"resp_ok","status":"completed","usage":{"input_tokens":15,"output_tokens":5}}}`),
		}, false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
	})

	t.Run("bare_error_then_completed_resets_to_billable", func(t *testing.T) {
		res, err := runScenario(t, [][]byte{
			[]byte(`{"type":"response.output_text.delta","delta":"hello"}`),
			[]byte(`{"type":"error","error":{"code":"transient_notice","message":"retrying"}}`),
			[]byte(`{"type":"response.completed","response":{"id":"resp_ok2","status":"completed","usage":{"input_tokens":15,"output_tokens":5}}}`),
		}, false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
	})

	t.Run("cyber_policy_response_failed_stays_billable", func(t *testing.T) {
		res, err := runScenario(t, [][]byte{
			[]byte(`{"type":"response.failed","response":{"id":"resp_cyber","status":"failed","usage":{"input_tokens":20,"output_tokens":1},"error":{"code":"cyber_policy","message":"blocked by policy"}}}`),
		}, false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError, "cyber_policy refusal must remain billable")
	})

	t.Run("balance_abort_stays_billable", func(t *testing.T) {
		bigDelta := strings.Repeat("a", 8192)
		res, err := runScenario(t, [][]byte{
			[]byte(`{"type":"response.output_text.delta","delta":"` + bigDelta + `"}`),
			[]byte(`{"type":"response.output_text.delta","delta":"` + bigDelta + `"}`),
			[]byte(`{"type":"response.completed","response":{"id":"resp_never","status":"completed","usage":{"input_tokens":15,"output_tokens":500}}}`),
		}, true)
		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
		require.Greater(t, res.Usage.OutputTokens, 0)
	})
}

func TestOpenAIWSForwarderV2_NonBillableAndRedaction(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newV2Svc := func(events [][]byte) (*OpenAIGatewayService, *Account) {
		cfg := newOpenAIWSV2TestConfig()
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
		pool := newOpenAIWSConnPool(cfg)
		pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: &openAIWSCaptureConn{events: events}})
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			httpUpstream:     &httpUpstreamRecorder{},
			cache:            &stubGatewayCache{},
			openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
			toolCorrector:    NewCodexToolCorrector(),
			openaiWSPool:     pool,
		}
		account := &Account{
			ID: 5901, Name: "openai-ws-v2-nb", Platform: PlatformOpenAI,
			Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
			Extra:       map[string]any{"responses_websockets_v2_enabled": true},
		}
		return svc, account
	}

	t.Run("response_failed_non_policy_waives_billing_stream_and_nonstream", func(t *testing.T) {
		const reqID = "20261201150000223344"
		for _, stream := range []bool{true, false} {
			for _, redact := range []bool{true, false} {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				bindGroupRedactOnContext(c, PlatformOpenAI, redact)

				svc, account := newV2Svc([][]byte{
					[]byte(`{"type":"response.failed","response":{"id":"resp_v2_fail","status":"failed","usage":{"input_tokens":33,"output_tokens":0},"error":{"type":"new_api_error","code":"server_error","message":"upstream https://relay.internal.example/v1 failed (request id: ` + reqID + `)"}}}`),
				})
				body := []byte(`{"model":"gpt-5.5","stream":false,"input":"hello"}`)
				if stream {
					body = []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`)
				}
				res, err := svc.Forward(context.Background(), c, account, body)
				require.NoError(t, err)
				require.NotNil(t, res)
				require.True(t, res.NonBillableUpstreamError)
				require.Equal(t, 33, res.Usage.InputTokens)
				if redact {
					require.NotContains(t, rec.Body.String(), "relay.internal.example")
					require.NotContains(t, rec.Body.String(), reqID)
					require.NotContains(t, rec.Body.String(), "new_api_error")
				} else {
					require.Contains(t, rec.Body.String(), "relay.internal.example")
					require.Contains(t, rec.Body.String(), reqID)
				}
			}
		}
	})

	t.Run("cyber_policy_response_failed_stays_billable", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		svc, account := newV2Svc([][]byte{
			[]byte(`{"type":"response.failed","response":{"id":"resp_v2_cyber","status":"failed","usage":{"input_tokens":19,"output_tokens":2},"error":{"code":"cyber_policy","message":"blocked by cyber policy"}}}`),
		})
		res, err := svc.Forward(context.Background(), c, account, []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
	})

	t.Run("normal_completed_stays_billable", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		svc, account := newV2Svc([][]byte{
			[]byte(`{"type":"response.completed","response":{"id":"resp_v2_ok","status":"completed","usage":{"input_tokens":12,"output_tokens":6}}}`),
		})
		res, err := svc.Forward(context.Background(), c, account, []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
	})

	t.Run("balance_abort_stays_billable", func(t *testing.T) {
		guard, _ := newFailingStreamPreauthGuard(t)
		c, _, ctx := newPreauthGinContext(t, "/v1/responses", guard)
		bigDelta := strings.Repeat("b", 8192)
		svc, account := newV2Svc([][]byte{
			[]byte(`{"type":"response.output_text.delta","delta":"` + bigDelta + `"}`),
			[]byte(`{"type":"response.output_text.delta","delta":"` + bigDelta + `"}`),
			[]byte(`{"type":"response.completed","response":{"id":"resp_v2_never","status":"completed","usage":{"input_tokens":10,"output_tokens":500}}}`),
		})
		res, err := svc.Forward(ctx, c, account, []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`))
		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
		require.Greater(t, res.Usage.OutputTokens, 0)
	})
}

func TestOpenAIWSHTTPBridge_NonBillableAndRedaction(t *testing.T) {
	gin.SetMode(gin.TestMode)

	payload := []byte(`{"type":"response.create","model":"gpt-5","input":"hi"}`)
	openAIAccount := &Account{ID: 6101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	t.Run("response_failed_redact_on_vs_off_and_non_billable", func(t *testing.T) {
		const reqID = "20261201150000334455"
		sseBody := "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_hb_1\",\"status\":\"failed\",\"usage\":{\"input_tokens\":28,\"output_tokens\":0},\"error\":{\"type\":\"new_api_error\",\"code\":\"server_error\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}}}\n\n"
		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			bindGroupRedactOnContext(c, PlatformOpenAI, redact)

			svc := &OpenAIGatewayService{
				cfg: &config.Config{},
				httpUpstream: &httpUpstreamRecorder{
					resp: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sseBody))},
				},
			}
			var writes [][]byte
			res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, openAIAccount, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func(frame []byte) error {
				writes = append(writes, append([]byte(nil), frame...))
				return nil
			})
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.NonBillableUpstreamError)
			require.Equal(t, 28, res.Usage.InputTokens)
			require.Len(t, writes, 1)
			if redact {
				require.NotContains(t, string(writes[0]), "relay.internal.example")
				require.NotContains(t, string(writes[0]), reqID)
				require.NotContains(t, string(writes[0]), "new_api_error")
			} else {
				require.Contains(t, string(writes[0]), "relay.internal.example")
				require.Contains(t, string(writes[0]), reqID)
			}
		}
	})

	t.Run("bare_error_synthesizes_non_billable_failure", func(t *testing.T) {
		const reqID = "20261201150000445566"
		sseBody := "data: {\"type\":\"error\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream https://relay.internal.example failed (request id: " + reqID + ")\"}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		bindGroupRedactOnContext(c, PlatformOpenAI, true)

		svc := &OpenAIGatewayService{
			cfg: &config.Config{},
			httpUpstream: &httpUpstreamRecorder{
				resp: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sseBody))},
			},
		}
		var writes [][]byte
		res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, openAIAccount, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func(frame []byte) error {
			writes = append(writes, append([]byte(nil), frame...))
			return nil
		})
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.NonBillableUpstreamError)
		require.Len(t, writes, 1)
		require.NotContains(t, string(writes[0]), "relay.internal.example")
		require.NotContains(t, string(writes[0]), reqID)
	})

	t.Run("bare_error_then_completed_stays_billable", func(t *testing.T) {
		sseBody := "data: {\"type\":\"error\",\"error\":{\"code\":\"transient_notice\",\"message\":\"retryable\"}}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_hb_ok\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":4}}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{},
			httpUpstream: &httpUpstreamRecorder{
				resp: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sseBody))},
			},
		}
		res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, openAIAccount, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func([]byte) error { return nil })
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
	})

	t.Run("cyber_policy_stays_billable", func(t *testing.T) {
		sseBody := "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"resp_hb_cyber\",\"status\":\"failed\",\"usage\":{\"input_tokens\":18,\"output_tokens\":0},\"error\":{\"code\":\"cyber_policy\",\"message\":\"blocked by policy\"}}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{},
			httpUpstream: &httpUpstreamRecorder{
				resp: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sseBody))},
			},
		}
		res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, openAIAccount, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func([]byte) error { return nil })
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
	})

	t.Run("client_disconnect_mid_turn_stays_billable", func(t *testing.T) {
		sseBody := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial output from bridge\"}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		svc := &OpenAIGatewayService{
			cfg: &config.Config{},
			httpUpstream: &httpUpstreamRecorder{
				resp: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sseBody))},
			},
		}
		res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, openAIAccount, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func([]byte) error {
			return context.Canceled
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect)
		require.False(t, res.NonBillableUpstreamError)
		require.Greater(t, res.Usage.OutputTokens, 0)
	})

	t.Run("balance_abort_stays_billable", func(t *testing.T) {
		guard, _ := newFailingStreamPreauthGuard(t)
		c, _, ctx := newPreauthGinContext(t, "/v1/responses", guard)
		bigDelta := strings.Repeat("c", 8192)
		sseBody := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + bigDelta + "\"}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + bigDelta + "\"}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_hb_never\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":500}}}\n\n"
		svc := &OpenAIGatewayService{
			cfg: &config.Config{},
			httpUpstream: &httpUpstreamRecorder{
				resp: &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sseBody))},
			},
		}
		res, err := svc.proxyOpenAIWSHTTPBridgeTurn(ctx, c, openAIAccount, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func([]byte) error { return nil })
		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
		require.Greater(t, res.Usage.OutputTokens, 0)
	})
}

func TestAntigravityGeminiStreaming_RedactAndNonBillable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newAntigravityTestService(&config.Config{
		Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
	})

	t.Run("explicit_error_event_redact_on_vs_off_and_non_billable", func(t *testing.T) {
		const reqID = "20261201150000556677"
		sse := "event: error\n" +
			"data: {\"error\":{\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}}\n\n"
		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, redact)

			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
			res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			body := rec.Body.String()
			if redact {
				require.NotContains(t, body, "relay.internal.example")
				require.NotContains(t, body, reqID)
			} else {
				require.Contains(t, body, "relay.internal.example")
				require.Contains(t, body, reqID)
			}
		}
	})

	t.Run("financial_error_sets_non_billable", func(t *testing.T) {
		sse := "data: {\"error\":{\"code\":402,\"status\":\"RESOURCE_EXHAUSTED\",\"message\":\"insufficient_quota on relay.internal.example\"}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, false)

		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
	})

	t.Run("content_policy_block_stays_billable", func(t *testing.T) {
		sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"\"}]},\"finishReason\":\"SAFETY\"}],\"usageMetadata\":{\"promptTokenCount\":25,\"candidatesTokenCount\":0}}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.nonBillableUpstreamError, "Gemini SAFETY finishReason must remain billable")
		require.Equal(t, 25, res.usage.InputTokens)
	})

	t.Run("balance_abort_stays_billable", func(t *testing.T) {
		guard, _ := newFailingStreamPreauthGuard(t)
		c, _, _ := newPreauthGinContext(t, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", guard)
		body := newPreauthClosingBody(buildGeminiAbortSSE("text", true))
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: body}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, res)
		require.True(t, res.balanceAborted)
		require.False(t, res.nonBillableUpstreamError)
	})
}

func TestAntigravityClaudeStreaming_RedactAndNonBillable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := newAntigravityTestService(&config.Config{
		Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
	})

	t.Run("explicit_error_event_redact_on_vs_off_and_non_billable", func(t *testing.T) {
		const reqID = "20261201150000667788"
		sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}],\"usageMetadata\":{\"promptTokenCount\":18,\"candidatesTokenCount\":3}}}\n\n" +
			"event: error\n" +
			"data: {\"error\":{\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}}\n\n"
		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, redact)

			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
			res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
			var streamErr *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &streamErr)
			require.True(t, streamErr.ResponseWritten)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			require.Equal(t, 18, res.usage.InputTokens)

			body := rec.Body.String()
			require.Contains(t, body, "event: error")
			if redact {
				require.NotContains(t, body, "relay.internal.example")
				require.NotContains(t, body, reqID)
			} else {
				require.Contains(t, body, "relay.internal.example")
				require.Contains(t, body, reqID)
			}
		}
	})

	t.Run("financial_error_sets_non_billable", func(t *testing.T) {
		sse := "data: {\"error\":{\"code\":402,\"status\":\"RESOURCE_EXHAUSTED\",\"message\":\"insufficient_quota on relay.internal.example\"}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, false)

		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
	})

	t.Run("content_policy_safety_stays_billable", func(t *testing.T) {
		sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"blocked\"}]},\"finishReason\":\"SAFETY\"}],\"usageMetadata\":{\"promptTokenCount\":22,\"candidatesTokenCount\":2}}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.nonBillableUpstreamError)
	})

	t.Run("nonstream_collect_explicit_error_redacts_and_waives_billing", func(t *testing.T) {
		const reqID = "20261201150000778899"
		sse := "event: error\n" +
			"data: {\"error\":{\"code\":503,\"status\":\"UNAVAILABLE\",\"message\":\"upstream https://relay.internal.example/v1 overloaded (request id: " + reqID + ")\"}}\n\n"
		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, redact)

			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(sse))}
			res, err := svc.handleClaudeStreamToNonStreaming(c, resp, time.Now(), "claude-sonnet-4-5")
			var streamErr *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &streamErr)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			if redact {
				require.NotContains(t, rec.Body.String(), "relay.internal.example")
				require.NotContains(t, rec.Body.String(), reqID)
			} else {
				require.Contains(t, rec.Body.String(), "relay.internal.example")
				require.Contains(t, rec.Body.String(), reqID)
			}
		}
	})
}

func TestBedrockStreaming_RedactAndNonBillable(t *testing.T) {
	gin.SetMode(gin.TestMode)

	account := &Account{ID: 7101, Platform: PlatformAnthropic, Type: AccountTypeBedrock}
	reqBody := []byte(`{"model":"claude-sonnet-4-5","stream":true,"messages":[{"role":"user","content":"hello bedrock"}]}`)

	t.Run("chunk_error_event_redact_on_vs_off_and_skip_incomplete_estimate", func(t *testing.T) {
		const reqID = "20261201150000889900"
		frames := bedrockFrames(
			bedrockStartEvent(),
			bedrockBlockStartEvent,
			bedrockDeltaEvent("partial answer from bedrock"),
			`{"type":"error","error":{"type":"new_api_error","message":"upstream https://relay.internal.example/v1 failed (request id: `+reqID+`)"}}`,
		)
		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAnthropic, redact)

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}, "X-Amzn-Requestid": {"req_br_hdr"}},
				Body:       io.NopCloser(strings.NewReader(frames)),
			}
			svc := &GatewayService{cfg: &config.Config{}}
			sr, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-5")
			var streamErr *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &streamErr)
			require.True(t, streamErr.ResponseWritten)
			require.NotNil(t, sr)
			require.True(t, sr.nonBillableUpstreamError)
			require.False(t, sr.incompleteStream)

			outEst, inEst := applyIncompleteAnthropicStreamUsage(account, sr, reqBody, "claude-sonnet-4-5", "req_br_hdr", err)
			require.Zero(t, outEst, "explicit Bedrock error must not trigger incomplete output estimation")
			require.Zero(t, inEst, "explicit Bedrock error must not trigger incomplete input estimation")

			partial := partialStreamUsageResult(c, resp, sr, "claude-sonnet-4-5", "claude-sonnet-4-5", time.Now(), err)
			require.NotNil(t, partial)
			require.True(t, partial.NonBillableUpstreamError)

			body := rec.Body.String()
			require.Contains(t, body, "event: error")
			if redact {
				require.NotContains(t, body, "relay.internal.example")
				require.NotContains(t, body, reqID)
				require.NotContains(t, body, "new_api_error")
			} else {
				require.Contains(t, body, "relay.internal.example")
				require.Contains(t, body, reqID)
			}
		}
	})

	t.Run("eventstream_exception_frame_redact_on_vs_off_and_non_billable", func(t *testing.T) {
		const reqID = "20261201150000990011"
		var buf bytes.Buffer
		_, _ = buf.WriteString(bedrockFrames(
			bedrockStartEvent(),
			bedrockBlockStartEvent,
			bedrockDeltaEvent("partial answer before exception"),
		))
		_, _ = buf.Write(buildBedrockExceptionEventStreamFrame(
			":exception-type",
			"throttlingException",
			[]byte(`{"message":"throttled by https://relay.internal.example/bedrock (request id: `+reqID+`)"}`),
		))
		rawFrames := buf.Bytes()

		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAnthropic, redact)

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}, "X-Amzn-Requestid": {"req_br_ex"}},
				Body:       io.NopCloser(bytes.NewReader(rawFrames)),
			}
			svc := &GatewayService{cfg: &config.Config{}}
			sr, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-5")
			var streamErr *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &streamErr)
			require.True(t, streamErr.ResponseWritten)
			require.Equal(t, http.StatusTooManyRequests, streamErr.StatusCode)
			require.NotNil(t, sr)
			require.True(t, sr.nonBillableUpstreamError)
			require.False(t, sr.incompleteStream)

			outEst, inEst := applyIncompleteAnthropicStreamUsage(account, sr, reqBody, "claude-sonnet-4-5", "req_br_ex", err)
			require.Zero(t, outEst)
			require.Zero(t, inEst)

			body := rec.Body.String()
			require.Contains(t, body, "event: error")
			require.Contains(t, body, "rate_limit_error")
			if redact {
				require.NotContains(t, body, "relay.internal.example")
				require.NotContains(t, body, reqID)
			} else {
				require.Contains(t, body, "relay.internal.example")
				require.Contains(t, body, reqID)
			}
		}
	})

	t.Run("financial_error_chunk_sets_non_billable", func(t *testing.T) {
		frames := bedrockFrames(
			bedrockStartEvent(),
			`{"type":"error","error":{"type":"upstream_error","code":"insufficient_quota","message":"quota exceeded on relay.internal.example"}}`,
		)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		bindGroupRedactOnContext(c, PlatformAnthropic, false)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
			Body:       io.NopCloser(strings.NewReader(frames)),
		}
		svc := &GatewayService{cfg: &config.Config{}}
		sr, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, sr)
		require.True(t, sr.nonBillableUpstreamError)
		require.False(t, sr.incompleteStream)
		require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
	})

	t.Run("claude_refusal_stop_reason_stays_billable", func(t *testing.T) {
		frames := bedrockFrames(
			bedrockStartEvent(),
			`{"type":"message_delta","delta":{"stop_reason":"refusal"},"usage":{"output_tokens":0}}`,
			`{"type":"message_stop"}`,
		)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
			Body:       io.NopCloser(strings.NewReader(frames)),
		}
		svc := &GatewayService{cfg: &config.Config{}}
		sr, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, sr)
		require.False(t, sr.nonBillableUpstreamError)
		require.True(t, sr.usage.Refusal)
	})

	t.Run("balance_abort_stays_billable", func(t *testing.T) {
		guard, _ := newFailingStreamPreauthGuard(t)
		c, _, ctx := newPreauthGinContext(t, "/v1/messages", guard)
		frames := bedrockFrames(
			bedrockStartEvent(),
			bedrockBlockStartEvent,
			bedrockDeltaEvent(strings.Repeat("x", 8192)),
			bedrockDeltaEvent(strings.Repeat("y", 8192)),
		)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
			Body:       io.NopCloser(strings.NewReader(frames)),
		}
		svc := &GatewayService{cfg: &config.Config{}}
		sr, err := svc.handleBedrockStreamingResponse(ctx, resp, c, account, time.Now(), "claude-sonnet-4-5")
		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, sr)
		require.False(t, sr.nonBillableUpstreamError)
		require.True(t, sr.incompleteStream)
		outEst, _ := applyIncompleteAnthropicStreamUsage(account, sr, reqBody, "claude-sonnet-4-5", "req_br_bal", err)
		require.Greater(t, outEst, 0)
		partial := partialStreamUsageResult(c, resp, sr, "claude-sonnet-4-5", "claude-sonnet-4-5", time.Now(), err)
		require.NotNil(t, partial)
		require.False(t, partial.NonBillableUpstreamError)
	})
}

func TestBedrockForward_ExceptionDoesNotTriggerIncompleteBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const reqID = "20261201150000102030"
	var buf bytes.Buffer
	_, _ = buf.WriteString(bedrockFrames(
		bedrockStartEvent(),
		bedrockBlockStartEvent,
		bedrockDeltaEvent("delivered before bedrock exception"),
	))
	_, _ = buf.Write(buildBedrockExceptionEventStreamFrame(
		":message-type",
		"error",
		[]byte(`{"message":"internal error on https://relay.internal.example (request id: `+reqID+`)"}`),
	))
	rawFrames := buf.Bytes()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	bindGroupRedactOnContext(c, PlatformAnthropic, true)

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}, "X-Amzn-Requestid": {"req_br_fwd_hdr"}},
			Body:       io.NopCloser(bytes.NewReader(rawFrames)),
		},
	}
	svc := &GatewayService{
		cfg:          &config.Config{},
		httpUpstream: upstream,
	}
	account := &Account{
		ID:          7102,
		Name:        "bedrock-apikey",
		Platform:    PlatformAnthropic,
		Type:        AccountTypeBedrock,
		Credentials: map[string]any{"auth_mode": "apikey", "api_key": "test-key-must-not-leak", "region": "us-east-1"},
	}
	body := []byte(`{"model":"claude-sonnet-4-5","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
	parsed, err := ParseGatewayRequest(NewRequestBodyRef(body), "")
	require.NoError(t, err)

	res, fwdErr := svc.forwardBedrock(context.Background(), c, account, parsed, time.Now())
	var streamErr *AnthropicPassthroughStreamError
	require.ErrorAs(t, fwdErr, &streamErr)
	require.True(t, streamErr.ResponseWritten)
	require.NotNil(t, res)
	require.True(t, res.NonBillableUpstreamError)
	// Must keep observed message_start input tokens and provisional output=1 without running output estimation.
	require.Equal(t, anthropicDisconnectInput, res.Usage.InputTokens)
	require.Equal(t, 1, res.Usage.OutputTokens)
	require.NotContains(t, rec.Body.String(), "relay.internal.example")
	require.NotContains(t, rec.Body.String(), reqID)
}

func TestAntigravityForward_PropagatesNonBillableUpstreamError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("ForwardGemini_propagates_non_billable_and_zeros_image_count", func(t *testing.T) {
		const reqID = "20261201150000405060"
		sse := "event: error\n" +
			"data: {\"error\":{\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example failed (request id: " + reqID + ")\"}}\n\n"
		upstream := &preauthStaticUpstream{fn: func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_ag_fg_hdr"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		}}
		svc := NewAntigravityGatewayService(
			nil,
			nil,
			nil,
			&AntigravityTokenProvider{},
			nil,
			upstream,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash-image:streamGenerateContent", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, true)

		account := &Account{
			ID:          8101,
			Name:        "ag-gemini",
			Platform:    PlatformAntigravity,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "test-token", "project_id": "test-project"},
		}
		reqBody := []byte(`{"contents":[{"role":"user","parts":[{"text":"draw a cat"}]}]}`)
		res, err := svc.ForwardGemini(context.Background(), c, account, "gemini-2.5-flash-image", "streamGenerateContent", true, reqBody, false)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.NonBillableUpstreamError)
		require.Zero(t, res.ImageCount, "non-billable upstream error on image model must not assign default image count")
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
		require.NotContains(t, rec.Body.String(), reqID)
	})

	t.Run("Forward_claude_stream_propagates_non_billable", func(t *testing.T) {
		const reqID = "20261201150000708090"
		sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}],\"usageMetadata\":{\"promptTokenCount\":14,\"candidatesTokenCount\":2}}}\n\n" +
			"event: error\n" +
			"data: {\"error\":{\"code\":503,\"status\":\"UNAVAILABLE\",\"message\":\"upstream https://relay.internal.example failed (request id: " + reqID + ")\"}}\n\n"
		upstream := &preauthStaticUpstream{fn: func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_ag_fc_hdr"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		}}
		svc := NewAntigravityGatewayService(
			nil,
			nil,
			nil,
			&AntigravityTokenProvider{},
			nil,
			upstream,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, true)

		account := &Account{
			ID:          8102,
			Name:        "ag-claude",
			Platform:    PlatformAntigravity,
			Type:        AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "test-token", "project_id": "test-project"},
		}
		reqBody := []byte(`{"model":"claude-sonnet-4-5","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
		res, err := svc.Forward(context.Background(), c, account, reqBody, false)
		var streamErr *AnthropicPassthroughStreamError
		require.ErrorAs(t, err, &streamErr)
		require.True(t, streamErr.ResponseWritten)
		require.NotNil(t, res)
		require.True(t, res.NonBillableUpstreamError)
		require.Equal(t, 14, res.Usage.InputTokens)
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
		require.NotContains(t, rec.Body.String(), reqID)
	})
}

func TestStreamRedactAndNonBillable_ReviewRegressionCases(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("antigravity_gemini_streaming_flat_error_after_comment_and_status_type_mapping", func(t *testing.T) {
		const reqID = "20261201153000111111"
		sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Check relay.example.com when build failed with error\"}]}}]}}\n\n" +
			"event: error\n" +
			": keepalive comment\n" +
			"data: {\"code\":500,\"status\":\"INTERNAL\",\"message\":\"upstream https://relay.internal.example/v1 failed (request id: " + reqID + ")\"}\n\n"

		svc := NewAntigravityGatewayService(
			nil, nil, nil, nil, nil, nil,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)
		for _, redact := range []bool{true, false} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, redact)

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}
			res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)

			out := rec.Body.String()
			// Normal generated prose mentioning "error"/"failed" and a domain must remain untouched.
			require.Contains(t, out, "Check relay.example.com when build failed with error")
			if redact {
				require.NotContains(t, out, "relay.internal.example")
				require.NotContains(t, out, reqID)
			} else {
				require.Contains(t, out, "relay.internal.example")
				require.Contains(t, out, reqID)
			}
		}

		// Inline 429 new_api_error must map to rate_limit_error using sig.Status rather than generic upstream_error.
		inline429 := "data: {\"error\":{\"code\":429,\"type\":\"new_api_error\",\"status\":\"RESOURCE_EXHAUSTED\",\"message\":\"throttled by https://relay.internal.example (request id: " + reqID + ")\"}}\n\n"
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, true)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(inline429)),
		}
		res, err := svc.handleGeminiStreamingResponse(c, resp, time.Now())
		require.NoError(t, err)
		require.True(t, res.nonBillableUpstreamError)
		require.Contains(t, rec.Body.String(), `"rate_limit_error"`)
		require.NotContains(t, rec.Body.String(), "new_api_error")
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
		require.NotContains(t, rec.Body.String(), reqID)
	})

	t.Run("antigravity_gemini_nonstream_flat_error_and_partial_then_error", func(t *testing.T) {
		const reqID = "20261201153000222222"
		svc := NewAntigravityGatewayService(
			nil, nil, nil, nil, nil, nil,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)

		// Partial text followed by flat event: error must return the redacted error object, not the partial candidate.
		sse := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial text\"}]}}]}}\n\n" +
			"event: error\n" +
			"data: {\"code\":503,\"status\":\"UNAVAILABLE\",\"message\":\"upstream https://relay.internal.example overloaded (request id: " + reqID + ")\"}\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, true)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		res, err := svc.handleGeminiStreamToNonStreaming(c, resp, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		out := rec.Body.String()
		require.NotContains(t, out, "partial text", "explicit error must not be masked by partial candidate")
		require.NotContains(t, out, "relay.internal.example")
		require.NotContains(t, out, reqID)
		require.Contains(t, out, "UNAVAILABLE")
	})

	t.Run("antigravity_claude_streaming_anthropic_error_envelope_preserves_semantics", func(t *testing.T) {
		const reqID = "20261201153000333333"
		sse := "event: error\n" +
			"data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"busy on https://relay.internal.example (request id: " + reqID + ")\"}}\n\n"
		svc := NewAntigravityGatewayService(
			nil, nil, nil, nil, nil, nil,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		bindGroupRedactOnContext(c, PlatformAntigravity, true)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		var streamErr *AnthropicPassthroughStreamError
		require.ErrorAs(t, err, &streamErr)
		require.Equal(t, 529, streamErr.StatusCode)
		require.Equal(t, "overloaded_error", streamErr.ErrorType)
		require.True(t, res.nonBillableUpstreamError)
		require.Contains(t, rec.Body.String(), `"overloaded_error"`)
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
		require.NotContains(t, rec.Body.String(), reqID)
	})

	t.Run("openai_ws_response_done_failed_redacts_and_waives_billing_across_all_three_paths", func(t *testing.T) {
		const reqID = "20261201153000444444"
		failedDone := `{"type":"response.done","response":{"id":"resp_done_fail","status":"failed","usage":{"input_tokens":77,"output_tokens":0},"error":{"type":"new_api_error","code":"server_error","message":"failed via https://relay.internal.example (request id: ` + reqID + `)"}}}`

		// 1) HTTP bridge
		{
			body := "data: " + failedDone + "\n\n"
			svc := &OpenAIGatewayService{
				cfg: &config.Config{},
				httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			bindGroupRedactOnContext(c, PlatformOpenAI, true)
			payload := []byte(`{"type":"response.create","model":"gpt-5","input":"hi"}`)
			var writes [][]byte
			res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, &Account{ID: 6101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1}, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func(frame []byte) error {
				writes = append(writes, append([]byte(nil), frame...))
				return nil
			})
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.NonBillableUpstreamError)
			require.Len(t, writes, 1)
			require.NotContains(t, string(writes[0]), "relay.internal.example")
			require.NotContains(t, string(writes[0]), reqID)
			require.NotContains(t, string(writes[0]), "new_api_error")
		}

		// 2) WS v2 (streaming and non-streaming)
		for _, stream := range []bool{true, false} {
			cfg := newOpenAIWSV2TestConfig()
			cfg.Security.URLAllowlist.Enabled = false
			cfg.Security.URLAllowlist.AllowInsecureHTTP = true
			cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
			pool := newOpenAIWSConnPool(cfg)
			pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: &openAIWSCaptureConn{events: [][]byte{[]byte(failedDone)}}})
			svc := &OpenAIGatewayService{
				cfg: cfg, httpUpstream: &httpUpstreamRecorder{}, cache: &stubGatewayCache{},
				openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(), openaiWSPool: pool,
			}
			account := &Account{
				ID: 6102, Name: "ws-v2-done-fail", Platform: PlatformOpenAI,
				Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
				Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
				Extra:       map[string]any{"responses_websockets_v2_enabled": true},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			bindGroupRedactOnContext(c, PlatformOpenAI, true)
			reqBody := `{"model":"gpt-5.1","stream":false,"input":"hi"}`
			if stream {
				reqBody = `{"model":"gpt-5.1","stream":true,"input":"hi"}`
			}
			res, err := svc.Forward(context.Background(), c, account, []byte(reqBody))
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.NonBillableUpstreamError)
			require.NotContains(t, rec.Body.String(), "relay.internal.example")
			require.NotContains(t, rec.Body.String(), reqID)
			require.NotContains(t, rec.Body.String(), "new_api_error")
		}
	})

	t.Run("openai_ws_http_bridge_non2xx_strips_request_id_when_redacting", func(t *testing.T) {
		const reqID = "20261201153000555555"
		errJSON := `{"error":{"type":"new_api_error","message":"upstream https://relay.internal.example failed (request id: ` + reqID + `)"}}`
		for _, redact := range []bool{true, false} {
			svc := &OpenAIGatewayService{
				cfg: &config.Config{},
				httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(errJSON)),
				}},
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
			bindGroupRedactOnContext(c, PlatformOpenAI, redact)
			payload := []byte(`{"type":"response.create","model":"gpt-5","input":"hi"}`)
			var writes [][]byte
			_, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, &Account{ID: 6103, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1}, "test-key-must-not-leak", payload, len(payload), "gpt-5", "", "", "", "", 2, func(frame []byte) error {
				writes = append(writes, append([]byte(nil), frame...))
				return nil
			})
			require.Error(t, err)
			require.Len(t, writes, 1)
			if redact {
				require.NotContains(t, string(writes[0]), "relay.internal.example")
				require.NotContains(t, string(writes[0]), reqID)
			} else {
				require.Contains(t, string(writes[0]), "relay.internal.example")
				require.Contains(t, string(writes[0]), reqID)
			}
		}
	})

	t.Run("openai_ws_v2_financial_error_redacted_even_with_group_redact_off", func(t *testing.T) {
		finErr := `{"type":"error","error":{"type":"upstream_error","code":"insufficient_quota","message":"余额不足 https://relay.internal.example"}}`
		cfg := newOpenAIWSV2TestConfig()
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
		pool := newOpenAIWSConnPool(cfg)
		pool.setClientDialerForTest(&openAIWSCaptureDialer{conn: &openAIWSCaptureConn{events: [][]byte{[]byte(finErr)}}})
		svc := &OpenAIGatewayService{
			cfg: cfg, httpUpstream: &httpUpstreamRecorder{}, cache: &stubGatewayCache{},
			openaiWSResolver: NewOpenAIWSProtocolResolver(cfg), toolCorrector: NewCodexToolCorrector(), openaiWSPool: pool,
		}
		account := &Account{
			ID: 6104, Name: "ws-v2-fin", Platform: PlatformOpenAI,
			Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
			Extra:       map[string]any{"responses_websockets_v2_enabled": true},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		bindGroupRedactOnContext(c, PlatformOpenAI, false)
		_, err := svc.Forward(context.Background(), c, account, []byte(`{"model":"gpt-5.1","stream":true,"input":"hi"}`))
		require.Error(t, err)
		require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
		require.NotContains(t, rec.Body.String(), "余额不足")
		require.NotContains(t, rec.Body.String(), "relay.internal.example")
	})

	t.Run("antigravity_outer_financial_envelope_writes_generic_error_after_unwrap", func(t *testing.T) {
		sse := "data: {\"response\":{},\"error\":{\"code\":402,\"message\":\"insufficient balance: 12.50\"}}\n\n"
		svc := NewAntigravityGatewayService(
			nil, nil, nil, nil, nil, nil,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)

		// 1) handleGeminiStreamToNonStreaming
		{
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, false)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}
			res, err := svc.handleGeminiStreamToNonStreaming(c, resp, time.Now())
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
			require.NotContains(t, rec.Body.String(), "12.50")
		}

		// 2) handleClaudeStreamingResponse
		{
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, false)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}
			res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
			require.NotContains(t, rec.Body.String(), "12.50")
		}
	})

	t.Run("antigravity_flat_named_error_financial_redacted_even_with_group_redact_off", func(t *testing.T) {
		sse := "event: error\ndata: {\"code\":402,\"message\":\"balance: 12.50\"}\n\n"
		svc := NewAntigravityGatewayService(
			nil, nil, nil, nil, nil, nil,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)

		// 1) handleClaudeStreamingResponse
		{
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, false)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}
			res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
			require.NotContains(t, rec.Body.String(), "12.50")
		}

		// 2) handleGeminiStreamToNonStreaming
		{
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", nil)
			bindGroupRedactOnContext(c, PlatformAntigravity, false)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}
			res, err := svc.handleGeminiStreamToNonStreaming(c, resp, time.Now())
			require.NoError(t, err)
			require.NotNil(t, res)
			require.True(t, res.nonBillableUpstreamError)
			require.Equal(t, http.StatusBadGateway, rec.Code)
			require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
			require.NotContains(t, rec.Body.String(), "12.50")
		}
	})

	t.Run("antigravity_claude_streaming_disconnect_after_error_then_delivered_output_stays_billable", func(t *testing.T) {
		pr, pw := io.Pipe()
		reqCtx, cancelReq := context.WithCancel(context.Background())
		defer cancelReq()

		svc := NewAntigravityGatewayService(
			nil, nil, nil, nil, nil, nil,
			NewSettingService(&antigravitySettingRepoStub{}, &config.Config{
				Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize},
			}),
			nil,
		)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(reqCtx)
		bindGroupRedactOnContext(c, PlatformAntigravity, true)

		go func() {
			_, _ = pw.Write([]byte("event: error\ndata: {\"code\":503,\"status\":\"UNAVAILABLE\",\"message\":\"transient\"}\n\n"))
			_, _ = pw.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"delivered output before client disconnect\"}]}}]}}\n\n"))
			time.Sleep(30 * time.Millisecond)
			cancelReq()
			_ = pw.CloseWithError(context.Canceled)
		}()

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       pr,
		}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.False(t, res.nonBillableUpstreamError, "delivered output after a transient error must stay billable on disconnect")
		require.Contains(t, rec.Body.String(), "delivered output before client disconnect")
	})

	t.Run("bedrock_model_stream_error_original_fields_financial_redacted_even_with_group_redact_off", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
		}{
			{
				name:    "originalStatusCode_402",
				payload: `{"originalStatusCode":402,"originalMessage":"upstream payment required"}`,
			},
			{
				name:    "originalMessage_balance_with_500",
				payload: `{"originalStatusCode":500,"originalMessage":"insufficient balance; balance=12.34"}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				frame := buildBedrockExceptionEventStreamFrame(":exception-type", "modelStreamErrorException", []byte(tc.payload))
				svc := &GatewayService{cfg: &config.Config{}}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				bindGroupRedactOnContext(c, PlatformAnthropic, false)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body:       io.NopCloser(bytes.NewReader(frame)),
				}
				res, err := svc.handleBedrockStreamingResponse(context.Background(), resp, c, &Account{ID: 6105, Platform: PlatformAnthropic}, time.Now(), "claude-sonnet-4-5")
				require.NoError(t, err)
				require.NotNil(t, res)
				require.True(t, res.nonBillableUpstreamError)
				require.Contains(t, rec.Body.String(), UpstreamUnavailableMessage)
				require.NotContains(t, rec.Body.String(), "12.34")
				require.NotContains(t, rec.Body.String(), "upstream payment required")
			})
		}
	})

	t.Run("openai_ws_http_bridge_grok_response_done_failed_403_refusal_returns_refusal_error", func(t *testing.T) {
		refusalDone := `{"type":"response.done","response":{"id":"resp_grok_refusal","status":"failed","usage":{"input_tokens":50,"output_tokens":0},"error":{"status_code":403,"code":"content_policy_violation","message":"I'm sorry, I can't help with that request."}}}`
		body := "data: " + refusalDone + "\n\n"
		svc := &OpenAIGatewayService{
			cfg: &config.Config{},
			httpUpstream: &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
		bindGroupRedactOnContext(c, PlatformGrok, true)
		payload := []byte(`{"type":"response.create","model":"grok-4","input":"hi"}`)
		var writes [][]byte
		res, err := svc.proxyOpenAIWSHTTPBridgeTurn(context.Background(), c, &Account{ID: 6106, Platform: PlatformGrok, Type: AccountTypeAPIKey, Concurrency: 1}, "test-key-must-not-leak", payload, len(payload), "grok-4", "", "", "", "", 2, func(frame []byte) error {
			writes = append(writes, append([]byte(nil), frame...))
			return nil
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), grokContentPolicyRejectionPrefix)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError, "Grok 403 refusal must stay billable so refusal fee runs")
		require.Len(t, writes, 1)
	})
}
