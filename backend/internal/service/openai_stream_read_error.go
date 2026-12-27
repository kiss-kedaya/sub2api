package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// OpenAIUpstreamHTTP2StreamErrorCode is returned to OpenAI-compatible clients
	// when an upstream HTTP/2 response stream is reset after the request started.
	OpenAIUpstreamHTTP2StreamErrorCode = "upstream_http2_stream_error"
	OpenAIUpstreamStreamReadErrorCode  = "upstream_stream_read_error"
	// OpenAIUpstreamStreamTruncatedCode is returned when an upstream SSE stream
	// closes *cleanly* before delivering any terminal signal. A clean EOF carries
	// no transport error, so without this classification a truncated generation is
	// indistinguishable from a successful one.
	OpenAIUpstreamStreamTruncatedCode = "upstream_stream_truncated"

	openAIStreamFailedAfterOutputKind = "stream_failed_after_output"
)

// ErrOpenAIUpstreamStreamTruncated marks an upstream SSE stream that ended at
// EOF — without a read error — before any terminal signal arrived.
var ErrOpenAIUpstreamStreamTruncated = errors.New("upstream stream ended before any terminal chunk")

type openAIUpstreamStreamReadError struct {
	cause         error
	clientCode    string
	clientMessage string
}

func (e *openAIUpstreamStreamReadError) Error() string {
	return fmt.Sprintf("stream usage incomplete: %v", e.cause)
}

func (e *openAIUpstreamStreamReadError) Unwrap() error { return e.cause }

func newOpenAIUpstreamStreamReadError(err error) error {
	err = normalizeNonClientCancelError(err)
	code, message := classifyOpenAIUpstreamStreamReadError(err)
	return &openAIUpstreamStreamReadError{
		cause:         err,
		clientCode:    code,
		clientMessage: message,
	}
}

// shouldClassifyOpenAIUpstreamStreamReadError excludes client cancellation and
// response-size enforcement from upstream retry.
func shouldClassifyOpenAIUpstreamStreamReadError(err error, contexts ...context.Context) bool {
	if err == nil || errors.Is(err, ErrUpstreamResponseBodyTooLarge) {
		return false
	}
	hasLiveContext := false
	for _, ctx := range contexts {
		if ctx == nil {
			continue
		}
		if ctx.Err() != nil {
			return false
		}
		hasLiveContext = true
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return hasLiveContext
	}
	return true
}

// isOpenAIUpstreamStreamReadFailure additionally excludes the local line-size
// limit and upstream stream-silence limit, which are handled on dedicated paths.
func isOpenAIUpstreamStreamReadFailure(err error, contexts ...context.Context) bool {
	return !errors.Is(err, bufio.ErrTooLong) &&
		!errors.Is(err, errOpenAIUpstreamWaitLimit) &&
		shouldClassifyOpenAIUpstreamStreamReadError(err, contexts...)
}

// recordOpenAIStreamReadErrorAfterOutput records an upstream read failure that
// can no longer fail over. It is diagnostics-only and writes nothing downstream.
// Returns true when an upstream error event was recorded.
func (s *OpenAIGatewayService) recordOpenAIStreamReadErrorAfterOutput(
	c *gin.Context,
	account *Account,
	passthrough bool,
	upstreamRequestID string,
	err error,
) bool {
	var requestContext context.Context
	if c != nil && c.Request != nil {
		requestContext = c.Request.Context()
	}
	if !isOpenAIUpstreamStreamReadFailure(err, requestContext) {
		return false
	}
	s.recordOpenAIStreamUpstreamError(
		c, account, passthrough, upstreamRequestID, openAIStreamFailedAfterOutputKind, nil,
		"OpenAI stream disconnected before completion: "+err.Error(),
	)
	return true
}

// OpenAIUpstreamStreamReadErrorDetails returns the stable, sanitized client
// classification attached to an upstream stream read failure.
func OpenAIUpstreamStreamReadErrorDetails(err error) (code, message string, ok bool) {
	var streamErr *openAIUpstreamStreamReadError
	if !errors.As(err, &streamErr) || streamErr == nil {
		return "", "", false
	}
	return streamErr.clientCode, streamErr.clientMessage, true
}

func classifyOpenAIUpstreamStreamReadError(err error) (code, message string) {
	if err != nil {
		if errors.Is(err, ErrOpenAIUpstreamStreamTruncated) {
			return OpenAIUpstreamStreamTruncatedCode, "Upstream response stream ended before completion"
		}
		lower := strings.ToLower(err.Error())
		// net/http's HTTP/2 stream error is unexported. Its stable text contains
		// "stream error: stream ID ..."; match only the transport signature and
		// never pass the original text to the client.
		if strings.Contains(lower, "stream error: stream id ") ||
			(strings.Contains(lower, "http2:") && strings.Contains(lower, "stream")) {
			return OpenAIUpstreamHTTP2StreamErrorCode, "Upstream HTTP/2 stream failed"
		}
	}
	return OpenAIUpstreamStreamReadErrorCode, "Upstream response stream was interrupted"
}

func isOpenAIUpstreamHTTP2StreamError(err error) bool {
	if err == nil {
		return false
	}
	if code, _, ok := OpenAIUpstreamStreamReadErrorDetails(err); ok {
		return code == OpenAIUpstreamHTTP2StreamErrorCode
	}
	code, _ := classifyOpenAIUpstreamStreamReadError(err)
	return code == OpenAIUpstreamHTTP2StreamErrorCode
}

// observeOpenAIUpstreamStreamReadError feeds non-client-disconnect HTTP/2
// upstream stream errors into the account circuit breaker using its dedicated
// ObserveUpstreamStreamError path so the already-counted HTTP 200 header is
// promoted rather than double-counted.
func (s *OpenAIGatewayService) observeOpenAIUpstreamStreamReadError(
	ctx context.Context,
	account *Account,
	err error,
	clientDisconnected bool,
) {
	if s == nil || account == nil || account.ID <= 0 || err == nil || clientDisconnected {
		return
	}
	if !account.IsCircuitBreakerEnabled() {
		return
	}
	if ctx == nil || ctx.Err() != nil {
		return
	}
	if s.rateLimitService == nil {
		return
	}
	breaker := s.rateLimitService.AccountCircuitBreaker()
	if breaker == nil {
		return
	}
	if !isOpenAIUpstreamHTTP2StreamError(err) {
		return
	}
	breaker.ObserveUpstreamStreamError(ctx, account.ID, err)
}
