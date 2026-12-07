//go:build unit

package handler

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// #9252 + #8560: WS same-account retry contract honors RequestScopedTransient and OAuth 429 deadline.
func TestBatchD_WSSameAccountRetryAllowed(t *testing.T) {
	acc := &service.Account{ID: 601, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth}

	// Capacity shed with <=8s Retry-After (RetryableOnSameAccount=true, RequestScopedTransient=true).
	shortShed := &service.UpstreamFailoverError{
		StatusCode:             http.StatusServiceUnavailable,
		RetryableOnSameAccount: true,
		RequestScopedTransient: true,
	}
	require.True(t, wsSameAccountRetryAllowed(acc, shortShed, 0))

	// Capacity shed with >8s Retry-After sets RetryableOnSameAccount=false -> switch accounts.
	longShed := &service.UpstreamFailoverError{
		StatusCode:             http.StatusServiceUnavailable,
		RetryableOnSameAccount: false,
		RequestScopedTransient: true,
		UpstreamRetryAfter:     60 * time.Second,
	}
	require.False(t, wsSameAccountRetryAllowed(acc, longShed, 0))

	// OAuth 429 with active deadline remains retryable on same account.
	oauth429 := &service.UpstreamFailoverError{
		StatusCode:               http.StatusTooManyRequests,
		RetryableOnSameAccount:   true,
		SameAccountRetryDeadline: time.Now().Add(5 * time.Second),
	}
	require.True(t, wsSameAccountRetryAllowed(acc, oauth429, 0))
}

// #9239: OpenAI WS user-slot wait error classification maps queue timeout/full/cancel to non-fatal (false, nil).
func TestBatchD_ClassifyOpenAIWSUserSlotError(t *testing.T) {
	acquired, err := classifyOpenAIWSUserSlotError(context.Background(), nil)
	require.True(t, acquired)
	require.NoError(t, err)

	acquired, err = classifyOpenAIWSUserSlotError(context.Background(), &ConcurrencyError{SlotType: "user", IsTimeout: true})
	require.False(t, acquired)
	require.NoError(t, err)

	acquired, err = classifyOpenAIWSUserSlotError(context.Background(), &WaitQueueFullError{})
	require.False(t, acquired)
	require.NoError(t, err)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	acquired, err = classifyOpenAIWSUserSlotError(canceledCtx, errors.New("canceled"))
	require.False(t, acquired)
	require.NoError(t, err)

	redisErr := errors.New("redis connection reset")
	acquired, err = classifyOpenAIWSUserSlotError(context.Background(), redisErr)
	require.False(t, acquired)
	require.ErrorIs(t, err, redisErr)
}
