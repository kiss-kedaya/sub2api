//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIsGatewayForwardClientGone_RequiresMatchingClientCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	liveGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	liveGin.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	canceledGin.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(canceledCtx)

	dlCtx, dlCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer dlCancel()
	dlGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	dlGin.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(dlCtx)

	require.False(t, isGatewayForwardClientGone(liveGin, context.Canceled),
		"non-client context.Canceled while client is alive must not be logged as client_gone")
	require.False(t, isGatewayForwardClientGone(dlGin, context.Canceled),
		"client deadline exceeded must not cross-match upstream context.Canceled")
	require.True(t, isGatewayForwardClientGone(canceledGin, context.Canceled),
		"confirmed client context.Canceled remains client_gone")
	require.False(t, isGatewayForwardClientGone(canceledGin, &service.UpstreamFailoverError{StatusCode: http.StatusBadGateway}),
		"failover errors remain non-client-gone")
}

func TestOpenAIAccountSlotErrorShouldRotate_NonClientVsClientCancel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	liveGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	liveGin.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledGin, _ := gin.CreateTestContext(httptest.NewRecorder())
	canceledGin.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(canceledCtx)

	require.True(t, openAIAccountSlotErrorShouldRotate(liveGin, &WaitQueueFullError{SlotType: "account"}))
	require.False(t, openAIAccountSlotErrorShouldRotate(canceledGin, &WaitQueueFullError{SlotType: "account"}))
	require.False(t, openAIAccountSlotErrorShouldRotate(liveGin, context.Canceled))
}

func TestOpenAIGatewayEnsureForwardErrorResponse_ClientContextEndedVsAlive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &OpenAIGatewayHandler{}

	t.Run("alive client receives 502 fallback", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		require.True(t, h.ensureForwardErrorResponse(c, false))
		require.Equal(t, http.StatusBadGateway, rec.Code)
	})

	t.Run("canceled client classified 499 without body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		require.False(t, h.ensureForwardErrorResponse(c, false))
		require.Equal(t, statusClientClosedRequest, c.Writer.Status())
		require.Empty(t, rec.Body.String())
	})

	t.Run("deadline exceeded client classified 499 without body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		require.False(t, h.ensureForwardErrorResponse(c, false))
		require.Equal(t, statusClientClosedRequest, c.Writer.Status())
		require.Empty(t, rec.Body.String())
	})
}
