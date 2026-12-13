//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newUnredactedGroupGinContext(t *testing.T, method, target string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(method, target, nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
		ID:                   42,
		Platform:             PlatformAnthropic,
		RedactUpstreamErrors: false,
	}))
	c.Request = req
	require.False(t, ContextShouldRedactUpstreamErrors(c))
	return c, rec
}

func buildBedrockTestFrame(headers map[string]string, payload []byte) []byte {
	var headersBuf bytes.Buffer
	for name, value := range headers {
		_ = headersBuf.WriteByte(byte(len(name)))
		_, _ = headersBuf.WriteString(name)
		_ = headersBuf.WriteByte(7) // string header value type
		_ = binary.Write(&headersBuf, binary.BigEndian, uint16(len(value)))
		_, _ = headersBuf.WriteString(value)
	}
	headerBytes := headersBuf.Bytes()
	totalLen := uint32(12 + len(headerBytes) + len(payload) + 4)

	var prelude bytes.Buffer
	_ = binary.Write(&prelude, binary.BigEndian, totalLen)
	_ = binary.Write(&prelude, binary.BigEndian, uint32(len(headerBytes)))

	var frame bytes.Buffer
	_, _ = frame.Write(prelude.Bytes())
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(prelude.Bytes()))
	_, _ = frame.Write(headerBytes)
	_, _ = frame.Write(payload)
	_ = binary.Write(&frame, binary.BigEndian, crc32.ChecksumIEEE(frame.Bytes()))
	return frame.Bytes()
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_OpenAIResponseHandling(t *testing.T) {
	const promoText = "模型过载，请加QQ群：123456789 或联系客服 t.me/bad_relay"

	t.Run("buildOpenAIResponseFailedSSEForContext masks source and fallback promo", func(t *testing.T) {
		c, _ := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/responses")
		src := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"server_error","code":"upstream_error","message":"` + promoText + `"}}}`)
		sse := buildOpenAIResponseFailedSSEForContext(c, "resp_1", "gpt-5", src, "")
		require.NotContains(t, sse, "123456789")
		require.NotContains(t, sse, "t.me/bad_relay")
		require.Contains(t, sse, "[redacted]")

		fallbackSSE := buildOpenAIResponseFailedSSEForContext(c, "resp_2", "gpt-5", nil, "fallback QQ-987654321")
		require.NotContains(t, fallbackSSE, "987654321")
		require.Contains(t, fallbackSSE, "[redacted]")

		// Clean error remains untouched when group redaction is off.
		cleanSrc := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"invalid_request_error","code":"bad_param","message":"upstream https://private-relay.example/v1 failed"}}}`)
		cleanSSE := buildOpenAIResponseFailedSSEForContext(c, "resp_3", "gpt-5", cleanSrc, "")
		require.Contains(t, cleanSSE, "private-relay.example")
	})

	t.Run("sanitizeOpenAIResponseFailedEventForClientWithContext masks valid and malformed frames", func(t *testing.T) {
		c, _ := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/responses")

		validPayload := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"server_error","message":"` + promoText + `"}}}`)
		out, changed := sanitizeOpenAIResponseFailedEventForClientWithContext(c, validPayload, "response.failed", false)
		require.True(t, changed)
		require.NotContains(t, string(out), "123456789")
		require.NotContains(t, string(out), "t.me/bad_relay")
		require.Contains(t, string(out), "[redacted]")

		malformedPayload := []byte(`{"type":"error","message":"broken ` + promoText)
		malOut, malChanged := sanitizeOpenAIResponseFailedEventForClientWithContext(c, malformedPayload, "error", false)
		require.True(t, malChanged)
		require.NotContains(t, string(malOut), "123456789")
		require.NotContains(t, string(malOut), "t.me/bad_relay")
	})

	t.Run("writeGrokModerationRefusalProtocolError masks promo payload", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/responses")
		svc := &OpenAIGatewayService{}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
		account := &Account{ID: 1, Platform: PlatformGrok}
		payload := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"status_code":403,"code":"content_policy_violation","message":"I'm sorry, I can't help with that request. 请加QQ群：123456789"}}}`)
		err := svc.writeGrokModerationRefusalProtocolError(resp, c, account, payload)
		require.Error(t, err)
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_TypeAndMessageHelper(t *testing.T) {
	c, _ := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/messages")

	errType, errMsg := sanitizeClientUpstreamErrorTypeAndMessageForContext(
		c,
		http.StatusBadGateway,
		"new_api_error",
		"您的Key已作废，请加QQ-123456789 (request id: abc123)",
	)
	require.Equal(t, "new_api_error", errType)
	require.NotContains(t, errMsg, "123456789")
	require.NotContains(t, errMsg, "abc123")
	require.Contains(t, errMsg, "[redacted]")

	promoType, cleanMsg := sanitizeClientUpstreamErrorTypeAndMessageForContext(
		c,
		http.StatusBadGateway,
		"QQ#123456789",
		"upstream https://private-relay.example/v1 timeout",
	)
	require.NotContains(t, promoType, "123456789")
	require.Contains(t, promoType, "[redacted]")
	require.Equal(t, "upstream https://private-relay.example/v1 timeout", cleanMsg)
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_OpenAIImages(t *testing.T) {
	const promoMsg = "图片生成失败，请联系客服 QQ#123456789"

	t.Run("buildOpenAIImagesStreamErrorBodyFromUpstreamForContext", func(t *testing.T) {
		c, _ := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/images/generations")
		upErr := &OpenAIImagesUpstreamError{
			StatusCode: http.StatusBadGateway,
			ErrorType:  "upstream_error",
			Message:    promoMsg,
			RawMessage: promoMsg,
		}
		body := buildOpenAIImagesStreamErrorBodyFromUpstreamForContext(c, upErr)
		require.NotContains(t, string(body), "123456789")
		require.Contains(t, string(body), "[redacted]")
	})

	t.Run("writeOpenAIImagesUpstreamErrorResponse", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/images/generations")
		upErr := &OpenAIImagesUpstreamError{
			StatusCode: http.StatusBadRequest,
			ErrorType:  "invalid_request_error",
			Code:       "QQ-123456789",
			Param:      "prompt",
			Message:    promoMsg,
			RawMessage: promoMsg,
		}
		wrote := writeOpenAIImagesUpstreamErrorResponse(c, upErr)
		require.True(t, wrote)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})

	t.Run("writeOpenAIImagesStreamEvent", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/images/generations")
		svc := &OpenAIGatewayService{}
		payload := []byte(`{"type":"error","error":{"type":"upstream_error","message":"` + promoMsg + `"}}`)
		err := svc.writeOpenAIImagesStreamEvent(c, c.Writer, "error", payload)
		require.NoError(t, err)
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_AntigravityStreams(t *testing.T) {
	const promoMsg = "账号受限，请加QQ群：123456789 联系客服"

	t.Run("handleGeminiStreamToNonStreaming masks collected error", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent")
		svc := &AntigravityGatewayService{settingService: &SettingService{cfg: &config.Config{}}}
		sseBody := "data: " + `{"error":{"code":500,"status":"INTERNAL","message":"` + promoMsg + `"}}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		res, err := svc.handleGeminiStreamToNonStreaming(c, resp, time.Now())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})

	t.Run("collectClaudeStreamResponse masks non-stream error", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/messages")
		svc := &AntigravityGatewayService{settingService: &SettingService{cfg: &config.Config{}}}
		sseBody := "data: " + `{"error":{"code":500,"status":"INTERNAL","message":"` + promoMsg + `"}}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		_, res, err := svc.collectClaudeStreamResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})

	t.Run("handleClaudeStreamingResponse masks SSE error event", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/messages")
		svc := &AntigravityGatewayService{settingService: &SettingService{cfg: &config.Config{}}}
		sseBody := "data: " + `{"error":{"code":500,"status":"INTERNAL","message":"` + promoMsg + `"}}` + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		res, err := svc.handleClaudeStreamingResponse(c, resp, time.Now(), "claude-sonnet-4-5")
		require.Error(t, err)
		require.NotNil(t, res)
		require.True(t, res.nonBillableUpstreamError)
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_BedrockStream(t *testing.T) {
	const promoMsg = "上游异常，请加TG群 t.me/bad_relay 或 QQ-123456789"

	t.Run("bedrock exception frame masks vendor promo", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/messages")
		svc := &GatewayService{}
		exPayload, err := json.Marshal(map[string]string{"message": promoMsg})
		require.NoError(t, err)
		frame := buildBedrockTestFrame(map[string]string{
			":message-type":   "exception",
			":exception-type": "internalServerException",
		}, exPayload)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(frame)),
		}
		res, streamErr := svc.handleBedrockStreamingResponse(
			c.Request.Context(), resp, c, &Account{ID: 1, Platform: PlatformAnthropic}, time.Now(), "claude-sonnet-4-5",
		)
		require.Error(t, streamErr)
		require.NotNil(t, res)
		require.NotContains(t, rec.Body.String(), "bad_relay")
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})

	t.Run("bedrock error chunk masks vendor promo", func(t *testing.T) {
		c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1/messages")
		svc := &GatewayService{}
		innerErr := `{"type":"error","error":{"type":"api_error","message":"` + promoMsg + `"}}`
		chunkPayload, err := json.Marshal(map[string]string{
			"bytes": base64.StdEncoding.EncodeToString([]byte(innerErr)),
		})
		require.NoError(t, err)
		frame := buildBedrockTestFrame(map[string]string{
			":message-type": "event",
			":event-type":   "chunk",
		}, chunkPayload)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(frame)),
		}
		res, streamErr := svc.handleBedrockStreamingResponse(
			c.Request.Context(), resp, c, &Account{ID: 1, Platform: PlatformAnthropic}, time.Now(), "claude-sonnet-4-5",
		)
		require.Error(t, streamErr)
		require.NotNil(t, res)
		require.NotContains(t, rec.Body.String(), "bad_relay")
		require.NotContains(t, rec.Body.String(), "123456789")
		require.Contains(t, rec.Body.String(), "[redacted]")
	})
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_GeminiNativeErrorEvent(t *testing.T) {
	c, rec := newUnredactedGroupGinContext(t, http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse")
	svc := &GeminiMessagesCompatService{}
	// Explicit SSE event: error whose JSON lacks a top-level "error" field so
	// sanitizeClientUpstreamErrorBodyForContext(c, 200, ...) leaves it untouched,
	// exercising the framer.IsErrorEvent() guard at line 3855.
	sseBody := "event: error\ndata: " + `{"status":"INTERNAL","message":"请加QQ群：123456789 联系客服"}` + "\n\n"
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}
	res, err := svc.handleNativeStreamingResponse(
		c, resp, time.Now(), false, &Account{ID: 1, Platform: PlatformGemini}, "req_1", nil,
	)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotContains(t, rec.Body.String(), "123456789")
	require.Contains(t, rec.Body.String(), "[redacted]")
	require.True(t, gjson.Valid(strings.TrimSpace(strings.TrimPrefix(strings.Split(rec.Body.String(), "\n")[1], "data:"))))
}

func TestRefundBalanceRollbackRecorded_UsesTransactionContextClient(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	svc := &PaymentService{entClient: client}

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	const (
		orderID = "9988"
		action  = "REFUND_BALANCE_ROLLBACK_txtest"
		detail  = `{"source":"refund_gateway_failure"}`
	)
	_, err = CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:  orderID,
		Action:   action,
		Detail:   detail,
		Operator: "system",
	})
	require.NoError(t, err)

	// Inside txCtx, clientFromContext must query tx.Client() and see the uncommitted row.
	recorded, err := svc.refundBalanceRollbackRecorded(txCtx, orderID, action, detail)
	require.NoError(t, err)
	require.True(t, recorded)
}

func TestVendorPromoRedactionWhenGroupRedactionDisabled_OpenAIWSHTTPBridge(t *testing.T) {
	const promoMsg = "接口受限，请加QQ群：123456789 或访问 t.me/bad_relay"

	t.Run("non-2xx http bridge error masks promo", func(t *testing.T) {
		c, _ := newUnredactedGroupGinContext(t, http.MethodGet, "/v1/responses")
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","message":"` + promoMsg + `"}}`)),
		}}
		svc := &OpenAIGatewayService{
			cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			httpUpstream: upstream,
		}
		account := &Account{ID: 7101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1}
		payload := []byte(`{"type":"response.create","model":"gpt-5.5","stream":true,"input":"hi"}`)
		var clientFrames [][]byte
		_, err := svc.proxyOpenAIWSHTTPBridgeTurn(
			c.Request.Context(), c, account, "test-token", payload, len(payload),
			"gpt-5.5", "", "", "", "", 1,
			func(msg []byte) error {
				clientFrames = append(clientFrames, append([]byte(nil), msg...))
				return nil
			},
		)
		require.Error(t, err)
		require.NotEmpty(t, clientFrames)
		joined := string(bytes.Join(clientFrames, []byte("\n")))
		require.NotContains(t, joined, "123456789")
		require.NotContains(t, joined, "bad_relay")
		require.Contains(t, joined, "[redacted]")
	})

	t.Run("streamed response.failed frame masks promo", func(t *testing.T) {
		c, _ := newUnredactedGroupGinContext(t, http.MethodGet, "/v1/responses")
		sse := "event: response.failed\ndata: " + `{"type":"response.failed","response":{"id":"resp_f1","status":"failed","error":{"type":"server_error","code":"upstream_error","message":"` + promoMsg + `"}}}` + "\n\n"
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}}
		svc := &OpenAIGatewayService{
			cfg:          &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			httpUpstream: upstream,
		}
		account := &Account{ID: 7102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Concurrency: 1}
		payload := []byte(`{"type":"response.create","model":"gpt-5.5","stream":true,"input":"hi"}`)
		var clientFrames [][]byte
		_, err := svc.proxyOpenAIWSHTTPBridgeTurn(
			c.Request.Context(), c, account, "test-token", payload, len(payload),
			"gpt-5.5", "", "", "", "", 2,
			func(msg []byte) error {
				clientFrames = append(clientFrames, append([]byte(nil), msg...))
				return nil
			},
		)
		require.NoError(t, err)
		require.NotEmpty(t, clientFrames)
		joined := string(bytes.Join(clientFrames, []byte("\n")))
		require.NotContains(t, joined, "123456789")
		require.NotContains(t, joined, "bad_relay")
		require.Contains(t, joined, "[redacted]")
	})
}
