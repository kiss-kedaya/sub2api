package service

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ipnotice"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamengine"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	coderws "github.com/coder/websocket"
)

// ReadOpenAIWSClientMessage keeps one reader alive while control events send
// their close frame, then closes the transport and joins that reader.
func ReadOpenAIWSClientMessage(
	controlCtx context.Context,
	conn GatewayClientWebSocket,
	timeout time.Duration,
	timeoutStatus coderws.StatusCode,
	timeoutReason string,
) (coderws.MessageType, []byte, error) {
	return readOpenAIWSClientMessageWithTimeoutStart(
		controlCtx,
		conn,
		timeout,
		timeoutStatus,
		timeoutReason,
		nil,
		nil,
	)
}

// readOpenAIWSClientMessageWithTimeoutStart supports readers whose timeout
// starts after a state transition, such as a completed passthrough turn. When
// timeoutActive is nil, a positive timeout starts immediately.
func readOpenAIWSClientMessageWithTimeoutStart(
	controlCtx context.Context,
	conn GatewayClientWebSocket,
	timeout time.Duration,
	timeoutStatus coderws.StatusCode,
	timeoutReason string,
	timeoutStart <-chan struct{},
	timeoutActive func() bool,
) (coderws.MessageType, []byte, error) {
	if conn == nil {
		return 0, nil, errors.New("openai websocket client connection is nil")
	}
	if controlCtx == nil {
		controlCtx = context.Background()
	}
	return streamengine.ReadWSClientMessage(controlCtx, conn, streamengine.WSClientReadOptions{
		Timeout:       timeout,
		TimeoutStatus: timeoutStatus,
		TimeoutReason: timeoutReason,
		TimeoutStart:  timeoutStart,
		TimeoutActive: timeoutActive,
		OnPayload: func(payload []byte) []byte {
			capture := requestcapture.FromContext(controlCtx)
			capture.SetProtocol("websocket")
			capture.ClientFrame(payload)
			return ipnotice.NormalizeReplay(payload, ipnotice.Responses)
		},
		MapCancelClose: func(cause error) (coderws.StatusCode, string) {
			if errors.Is(cause, ErrOpenAIWSIngressLeaseLost) {
				return coderws.StatusTryAgainLater, "websocket ingress capacity lease lost; please reconnect"
			}
			return coderws.StatusGoingAway, "websocket request canceled"
		},
		WrapCloseError: func(status coderws.StatusCode, reason string, cause error) error {
			return NewOpenAIWSClientCloseError(status, reason, cause)
		},
	})
}
